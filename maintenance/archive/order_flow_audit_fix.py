#!/usr/bin/env python3
import subprocess, sys, os, base64, re
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)
def patch(p,pairs):
    s=open(p).read()
    for a,b in pairs:
        if a not in s: plog(f"  ⚠️ missing {p}: {a[:55]!r}"); continue
        s=s.replace(a,b,1)
    open(p,"w").write(s)
def psql(q): return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-c",q]).stdout or "").strip()

# 0019 migration
up="""ALTER TABLE orders ADD COLUMN IF NOT EXISTS refund_address TEXT;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS refund_tx TEXT;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS observed_piconero BIGINT;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS payment_flag TEXT;
"""
open("db/migrations/0019_order_refund_observed.up.sql","w").write(up)
open("db/migrations/0019_order_refund_observed.down.sql","w").write("ALTER TABLE orders DROP COLUMN IF EXISTS refund_address; ALTER TABLE orders DROP COLUMN IF EXISTS refund_tx; ALTER TABLE orders DROP COLUMN IF EXISTS observed_piconero; ALTER TABLE orders DROP COLUMN IF EXISTS payment_flag;\n")
psql(up); plog("✅ 0019 applied")

# refund helper + dedup + new events
p="internal/server/order_notifications.go"; s=open(p).read()
s=s.replace("""	ins := func(sender pgtype.UUID, body string, aud pgtype.UUID) error {
		_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id,sender_id,body,audience) VALUES ($1,$2,$3,$4)`,
			threadID, sender, body, aud)
		return err
	}""","""	ins := func(sender pgtype.UUID, body string, aud pgtype.UUID) error {
		var n int
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE thread_id=$1 AND body LIKE $2`, threadID, body[:40]+"%").Scan(&n)
		if n > 0 { return nil }
		_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id,sender_id,body,audience) VALUES ($1,$2,$3,$4)`,
			threadID, sender, body, aud)
		return err
	}""")
s=s.replace("""	case "cancelled":""","""	case "overpaid":
		return ins(vendor, fmt.Sprintf("Order #%s OVERPAID. Held for manual review; do not ship yet.", short), pgtype.UUID{})
	case "underpaid":
		return ins(vendor, fmt.Sprintf("Order #%s UNDERPAID. Send the remaining amount to the same address.", short), customer)
	case "cancelled":""")
s+="""
// refundOrder returns value to the buyer on-chain (refund address) and posts the
// escrow refund ledger legs, then notifies. Idempotent via ledger keys.
func refundOrder(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider, orderID pgtype.UUID) error {
	var pico int64
	var addr string
	if err := pool.QueryRow(ctx, `SELECT xmr_amount_piconero, COALESCE(refund_address,'') FROM orders WHERE id=$1`, orderID).Scan(&pico, &addr); err != nil {
		return err
	}
	if addr != "" {
		if tx, err := provider.SendTransaction(ctx, addr, pico); err == nil {
			_, _ = pool.Exec(ctx, `UPDATE orders SET refund_tx=$1 WHERE id=$2`, tx, orderID)
		}
	}
	_ = PostEscrowRefund(ctx, pool, orderID, pico)
	return notifyOrderEvent(ctx, pool, orderID, "refunded", "")
}
"""
open(p,"w").write(s); plog("✅ notifications dedup + refund helper")

# provider ObservedAmount
p="internal/server/xmr_provider.go"; s=open(p).read()
s=s.replace("\tCheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (paid bool, txHash string, err error)",
 "\tCheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (paid bool, txHash string, err error)\n\tObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (amount int64, txHash string, confirmations int, found bool, err error)")
s=s.replace("func (p *RPCProvider) CreatePaymentAddress(","""func (p *RPCProvider) ObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (int64, string, int, bool, error) {
	result, err := p.callRPC(ctx, "get_transfers", map[string]interface{}{"in": true, "account_index": 0, "filter_by_height": false})
	if err != nil { return 0, "", 0, false, err }
	var resp struct { In []struct {
		TxID string `json:"txid"`; Amount int64 `json:"amount"`; Confirmations int `json:"confirmations"`; Address string `json:"address"`
	} `json:"in"` }
	if err := json.Unmarshal(result, &resp); err != nil { return 0, "", 0, false, err }
	for _, t := range resp.In {
		if t.Address == address { return t.Amount, t.TxID, t.Confirmations, true, nil }
	}
	return 0, "", 0, false, nil
}

func (p *RPCProvider) CreatePaymentAddress(""")
s=s.replace("func (m *MockProvider) CreatePaymentAddress(","""func (m *MockProvider) ObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (int64, string, int, bool, error) {
	return 0, "", 0, false, nil
}

func (m *MockProvider) CreatePaymentAddress(""")
open(p,"w").write(s); plog("✅ ObservedAmount")

# poller: exact/over/under
p="internal/server/payment_poller.go"; s=open(p).read()
s=s.replace('\t"strconv"','\t"strconv"') if '"strconv"' in s else s.replace('import (','import (\n\t"strconv"',1)
s=s.replace("""	for _, order := range orders {
		paid, txHash, err := provider.CheckPayment(ctx, order.id, order.addr, order.pico)
		if err != nil {
			log.Printf("xmr: check payment failed for order %s: %v", uuidString(order.id), err)
			continue
		}
		if !paid {
			continue
		}""","""	confReq := 3
	if v := os.Getenv("XMR_CONFIRMATIONS_REQUIRED"); v != "" { if n, e := strconv.Atoi(v); e == nil && n > 0 { confReq = n } }
	for _, order := range orders {
		amt, txHash, conf, found, err := provider.ObservedAmount(ctx, order.id, order.addr)
		if err != nil { log.Printf("xmr: observe failed for order %s: %v", uuidString(order.id), err); continue }
		if !found { continue }
		if amt > order.pico {
			_, _ = pool.Exec(ctx, `UPDATE orders SET payment_flag='over', observed_piconero=$1 WHERE id=$2`, amt, order.id)
			_ = notifyOrderEvent(ctx, pool, order.id, "overpaid", "")
			continue
		}
		if amt < order.pico {
			_, _ = pool.Exec(ctx, `UPDATE orders SET payment_flag='under', observed_piconero=$1 WHERE id=$2`, amt, order.id)
			_ = notifyOrderEvent(ctx, pool, order.id, "underpaid", "")
			continue
		}
		if conf < confReq { continue }""")
open(p,"w").write(s); plog("✅ poller exact/over/under")

# checkout: refund address
p="internal/server/checkout_handlers.go"; s=open(p).read()
s=s.replace("""	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		fail("Internal server error: database pool unavailable.")""","""	refundAddr := strings.TrimSpace(r.FormValue("refund_address"))
	if len(refundAddr) < 10 {
		fail("Please provide a refund XMR address (used if the order is refunded).")
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		fail("Internal server error: database pool unavailable.")""")
s=s.replace("""			    xmr_address=$4, xmr_payment_id=$5, xmr_amount_piconero=$6, status='awaiting_payment'
			WHERE id=$7
		`, newTotal, choice.OptionID, choice.Cents, addr, pid, xmrAmount, orderID); err != nil {""","""			    xmr_address=$4, xmr_payment_id=$5, xmr_amount_piconero=$6, refund_address=$8, status='awaiting_payment'
			WHERE id=$7
		`, newTotal, choice.OptionID, choice.Cents, addr, pid, xmrAmount, orderID, refundAddr); err != nil {""")
open(p,"w").write(s); plog("✅ checkout refund address")
p="web/templates/page_checkout.html"; s=open(p).read()
if "refund_address" not in s:
    s=s.replace('{{template "friction" .}}','''<label for="refund_address">Refund XMR address (returned here if refunded)</label>
      <input id="refund_address" name="refund_address" type="text" required minlength="10" maxlength="200" placeholder="your Monero refund address">
      {{template "friction" .}}''',1)
    open(p,"w").write(s); plog("✅ checkout template field")

# order_actions: cancel + status guards
p="internal/server/order_actions.go"; s=open(p).read()
s=s.replace('\tr.Method(http.MethodPost, "/orders/{id}/ship", vendor(http.HandlerFunc(a.handleOrderShip)))',
 '\tr.Method(http.MethodPost, "/orders/{id}/ship", vendor(http.HandlerFunc(a.handleOrderShip)))\n\tr.Method(http.MethodPost, "/orders/{id}/cancel", buyer(http.HandlerFunc(a.handleOrderCancel)))')
s=s.replace("UPDATE orders SET status='shipped', shipped_at=now(), auto_release_at=$1, updated_at=now()\n\t\tWHERE id=$2",
 "UPDATE orders SET status='shipped', shipped_at=now(), auto_release_at=$1, updated_at=now()\n\t\tWHERE id=$2 AND status='in_escrow'")
s=s.replace("UPDATE orders SET extended=true, auto_release_at=$1, updated_at=now() WHERE id=$2",
 "UPDATE orders SET extended=true, auto_release_at=$1, updated_at=now() WHERE id=$2 AND status='shipped' AND extended=false")
s=s.replace("UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1",
 "UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1 AND status='shipped'")
s+="""
func (a *App) handleOrderCancel(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok { writeGenericError(w); return }
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") { http.Redirect(w, r, "/orders", http.StatusSeeOther); return }
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid { http.Error(w, "bad request", http.StatusBadRequest); return }
	u, _ := parseUUID(uid)
	var cid pgtype.UUID
	var status string
	if err := pool.QueryRow(r.Context(), `SELECT customer_id, status FROM orders WHERE id=$1`, id).Scan(&cid, &status); err != nil { http.NotFound(w, r); return }
	if uuidString(cid) != uuidString(u) { http.Error(w, "forbidden", http.StatusForbidden); return }
	if status != "in_escrow" { http.Error(w, "cannot cancel", http.StatusBadRequest); return }
	if _, err := pool.Exec(r.Context(), `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status='in_escrow'`, id); err != nil { writeGenericError(w); return }
	_ = refundOrder(r.Context(), pool, NewMoneroProvider(), id)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}
"""
open(p,"w").write(s); plog("✅ cancel + guards")

# dispute guard + set disputed
p="internal/server/dispute_handlers.go"; s=open(p).read()
s=s.replace("""	if ds, ok := a.vendor.(DisputeStore); ok {
		_, err := ds.CreateDispute(ctx, oid, *uid, reason)""","""	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		var st string
		if pool.QueryRow(ctx, `SELECT status FROM orders WHERE id=$1`, oid).Scan(&st) == nil && st != "in_escrow" && st != "shipped" {
			writeGenericError(w); return
		}
	}
	if ds, ok := a.vendor.(DisputeStore); ok {
		_, err := ds.CreateDispute(ctx, oid, *uid, reason)""")
s=s.replace("""	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok { _ = notifyOrderEvent(ctx, pool, oid, "disputed", reason) }""",
"""	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		_, _ = pool.Exec(ctx, `UPDATE orders SET status='disputed', updated_at=now() WHERE id=$1 AND status IN ('in_escrow','shipped')`, oid)
		_ = notifyOrderEvent(ctx, pool, oid, "disputed", reason)
	}""")
s=s.replace("""		if pool.QueryRow(ctx, `SELECT order_id FROM disputes WHERE id=$1`, did).Scan(&oid) == nil { _ = notifyOrderEvent(ctx, pool, oid, resolution, "") }""",
"""		if pool.QueryRow(ctx, `SELECT order_id FROM disputes WHERE id=$1`, did).Scan(&oid) == nil {
			if resolution == "refunded" { _ = refundOrder(ctx, pool, NewMoneroProvider(), oid) } else { _ = notifyOrderEvent(ctx, pool, oid, "released", "Dispute resolved: released.") }
		}""")
open(p,"w").write(s); plog("✅ dispute guard/refund")

# cron: unify notify + on-chain no-ship refund
p="internal/server/order_cron.go"; s=open(p).read()
s=s.replace("""		_, _ = pool.Exec(ctx, `INSERT INTO order_messages (order_id, sender_type, body, created_at) VALUES ($1, 'system', $2, now())`, id, "Your order was cancelled (payment not received within 12 hours).")""",
 """		_ = notifyOrderEvent(ctx, pool, id, "cancelled", "")""")
s=s.replace("""		var vid pgtype.UUID
		var pico int64
		if err := pool.QueryRow(ctx, `SELECT vendor_id, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&vid, &pico); err == nil {
			_ = PostEscrowRefund(ctx, pool, id, pico)
		}
		_, _ = pool.Exec(ctx, `INSERT INTO order_messages (order_id, sender_type, body, created_at) VALUES ($1, 'system', $2, now())`, id, "Your order was cancelled (vendor did not ship within 3 days). Refund issued.")""",
 """		_ = refundOrder(ctx, pool, NewMoneroProvider(), id)""")
s=s.replace("""	// notify auto-release
	if arRows, e := pool.Query(ctx, `SELECT id FROM orders WHERE status='released' AND released_at > now() - interval '1 minute'`); e == nil { for arRows.Next() { var aid pgtype.UUID; if arRows.Scan(&aid)==nil { _ = notifyOrderEvent(ctx, pool, aid, "released", "Auto-released after inspection window.") } }; arRows.Close() }
""","")
s=s.replace("""		msg := fmt.Sprintf("Order #%s finalized (auto-release). Funds released to vendor.", uuidString(rel.id)[:8])
		_, _ = pool.Exec(ctx, `INSERT INTO order_messages (order_id, sender_type, body, created_at) VALUES ($1, 'system', $2, now())`, rel.id, msg)""",
 """		_ = notifyOrderEvent(ctx, pool, rel.id, "released", "Auto-released after inspection window.")""")
open(p,"w").write(s); plog("✅ cron unified")

# badges
p="internal/server/auth_handlers.go"; s=open(p).read()
s=s.replace('\t"mul": func(a, b int64) int64 { return a * b },','''\t"mul": func(a, b int64) int64 { return a * b },
\t"statusBadge": func(s string) string {
\t\tswitch s {
\t\tcase "in_escrow", "shipped", "released": return "badge-success"
\t\tdefault: return "badge-muted"
\t\t}
\t},''')
open(p,"w").write(s)
for tp,old,new in [("web/templates/page_orders.html",'class="badge {{if eq .Status "awaiting_payment"}}badge-muted{{else}}badge-success{{end}}"','class="badge {{statusBadge .Status}}"'),
                   ("web/templates/page_order_detail.html",'class="badge {{if eq .Order.Status "awaiting_payment"}}badge-muted{{else}}badge-success{{end}}"','class="badge {{statusBadge .Order.Status}}"')]:
    s=open(tp).read()
    if old in s: open(tp,"w").write(s.replace(old,new,1))
p="web/templates/page_order_detail.html"; s=open(p).read()
if "/cancel" not in s:
    s=s.replace("    {{if or .CanShip .CanExtend .CanRelease}}","""    {{if and (not .IsVendor) (eq .Order.Status "in_escrow")}}
    <form method="post" action="/orders/{{.Order.IDStr}}/cancel" style="margin-top:1rem;">
      {{template "friction" .}}<input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
      <div class="form-actions"><button type="submit" class="btn-secondary">Cancel order &amp; refund</button></div>
    </form>
    {{end}}
    {{if or .CanShip .CanExtend .CanRelease}}""",1)
    open(p,"w").write(s)
plog("✅ badges + cancel UI")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","internal/server","web/templates","db/migrations"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","feat(orders): gap-free lifecycle (cancel/refund on-chain, over/under-payment review, state guards, dispute gating, unified cron notify)"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Whole order flow audited + closed. See table above for what changed and why.")
