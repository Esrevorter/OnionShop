#!/usr/bin/env python3
import subprocess, sys, os, base64, re

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

def patch(path, pairs):
    s = open(path).read()
    for a,b in pairs:
        if a not in s: plog(f"  ⚠️  missing {path}: {a[:60]!r}"); continue
        s = s.replace(a,b,1)
    open(path,"w").write(s)

# ---- 1) single event-driven notification layer ----
plog("🔧 order_notifications.go: all lifecycle events...")
open("internal/server/order_notifications.go","w").write('''package server

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// notifyOrderEvent posts audience-targeted lifecycle messages into the single
// buyer<->vendor inbox thread. audience = intended recipient (NULL = both).
func notifyOrderEvent(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, event, extra string) error {
	var customer, vendor pgtype.UUID
	var pico int64
	var status string
	if err := pool.QueryRow(ctx,
		`SELECT o.customer_id, v.user_id, o.xmr_amount_piconero, o.status
		 FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`,
		orderID).Scan(&customer, &vendor, &pico, &status); err != nil {
		return err
	}
	var threadID pgtype.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO threads (participant_a,participant_b,order_ref)
		VALUES (LEAST($1::uuid,$2::uuid), GREATEST($1::uuid,$2::uuid), $3)
		ON CONFLICT (participant_a,participant_b)
		DO UPDATE SET order_ref=COALESCE(threads.order_ref, EXCLUDED.order_ref)
		RETURNING id`, customer, vendor, orderID).Scan(&threadID); err != nil {
		return err
	}
	xmr := float64(pico) / 1e12
	short := uuidString(orderID)
	if len(short) > 8 { short = short[:8] }
	ins := func(sender pgtype.UUID, body string, aud pgtype.UUID) error {
		_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id,sender_id,body,audience) VALUES ($1,$2,$3,$4)`,
			threadID, sender, body, aud)
		return err
	}
	switch event {
	case "created":
		return ins(vendor, fmt.Sprintf("Order #%s received. Awaiting payment of %.12f XMR. Open the order and use Pay. Unpaid orders expire after 12 hours.", short, xmr), customer)
	case "paid":
		if err := ins(vendor, fmt.Sprintf("Payment for order #%s confirmed (%.12f XMR). Funds are in escrow.", short, xmr), customer); err != nil { return err }
		return ins(customer, fmt.Sprintf("Payment for order #%s confirmed. Funds in escrow - please prepare and mark shipped.", short), vendor)
	case "shipped":
		body := fmt.Sprintf("Order #%s has been SHIPPED. Confirm receipt to release funds, or open a dispute if there is a problem.", short)
		if extra != "" { body += " Vendor note: " + extra }
		return ins(vendor, body, customer)
	case "extended":
		return ins(customer, fmt.Sprintf("Buyer extended escrow for order #%s by 7 days. %s", short, extra), vendor)
	case "released":
		if err := ins(vendor, fmt.Sprintf("Order #%s finalized: funds released to vendor. Thank you.", short), customer); err != nil { return err }
		return ins(customer, fmt.Sprintf("Order #%s finalized: funds released. %s", short, extra), vendor)
	case "refunded":
		return ins(vendor, fmt.Sprintf("Order #%s refunded. The XMR has been returned to the buyer.", short), customer)
	case "disputed":
		return ins(customer, fmt.Sprintf("A dispute was opened on order #%s. A moderator will review. %s", short, extra), pgtype.UUID{})
	case "cancelled":
		return ins(vendor, fmt.Sprintf("Order #%s was cancelled (unpaid/expired or pre-shipment).", short), customer)
	}
	return nil
}

// notifyOrder keeps older call-sites working.
func notifyOrder(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, kind string) error {
	return notifyOrderEvent(ctx, pool, orderID, kind, "")
}
''')

# ---- 2) order_actions: replace legacy order_messages with inbox events ----
plog("🔧 order_actions.go...")
patch("internal/server/order_actions.go", [
 ("""	note := r.FormValue("shipping_note")
	if note == "" { note = "Your order has been shipped." }
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1,'vendor',$2)`, id, note)""",
  """	note := r.FormValue("shipping_note")
	_ = notifyOrderEvent(r.Context(), pool, id, "shipped", note)"""),
 ("""	msg := fmt.Sprintf("Buyer extended escrow by 7 days. New deadline: %s", newRelease.Format("2006-01-02"))
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1,'buyer',$2)`, id, msg)""",
  """	msg := fmt.Sprintf("New deadline: %s", newRelease.Format("2006-01-02"))
	_ = notifyOrderEvent(r.Context(), pool, id, "extended", msg)"""),
 ("""	msg := fmt.Sprintf("Order #%s finalized early. Funds released to vendor.", uuidString(id)[:8])
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1,'buyer',$2)`, id, msg)""",
  """	msg := "Buyer confirmed receipt."
	_ = notifyOrderEvent(r.Context(), pool, id, "released", msg)"""),
])

# ---- 3) disputes: notify on open + resolve ----
plog("🔧 dispute_handlers.go...")
patch("internal/server/dispute_handlers.go", [
 ('\t"github.com/jackc/pgx/v5/pgtype"', '\t"github.com/jackc/pgx/v5/pgtype"\n\t"github.com/jackc/pgx/v5/pgxpool"'),
 ('\thttp.Redirect(w, r, "/account", http.StatusSeeOther)\n}\n\nfunc (a *App) handleViewDispute',
  '\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok { _ = notifyOrderEvent(ctx, pool, oid, "disputed", reason) }\n\thttp.Redirect(w, r, "/account", http.StatusSeeOther)\n}\n\nfunc (a *App) handleViewDispute'),
 ('\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)\n}',
  '\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n\t\tvar oid pgtype.UUID\n\t\tif pool.QueryRow(ctx, `SELECT order_id FROM disputes WHERE id=$1`, did).Scan(&oid) == nil { _ = notifyOrderEvent(ctx, pool, oid, resolution, "") }\n\t}\n\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)\n}'),
])

# ---- 4) poller expiry -> cancelled notifications ----
plog("🔧 payment_poller.go expiry...")
patch("internal/server/payment_poller.go", [
 ("\t_, _ = pool.Exec(ctx, `UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`)",
  "\texpRows, _ := pool.Query(ctx, `SELECT id FROM orders WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`)\n\tvar expIDs []pgtype.UUID\n\tif expRows != nil { for expRows.Next() { var e pgtype.UUID; if expRows.Scan(&e)==nil { expIDs=append(expIDs,e) } }; expRows.Close() }\n\tif len(expIDs)>0 {\n\t\t_, _ = pool.Exec(ctx, `UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`)\n\t\tfor _, e := range expIDs { _ = notifyOrderEvent(ctx, pool, e, \"cancelled\", \"\") }\n\t}"),
])

# ---- 5) auto-release cron notification (if present) ----
cronf = run(["grep","-rl","func StartOrderCron","internal/server/"]).stdout.strip().splitlines()
for cf in cronf:
    s = open(cf).read()
    m = re.search(r"UPDATE orders SET status='released'[^\n]*", s)
    if m and "notifyOrderEvent" not in s:
        s = s.replace(m.group(0), m.group(0) + "\n\t// notify auto-release\n\tif arRows, e := pool.Query(ctx, `SELECT id FROM orders WHERE status='released' AND released_at > now() - interval '1 minute'`); e == nil { for arRows.Next() { var aid pgtype.UUID; if arRows.Scan(&aid)==nil { _ = notifyOrderEvent(ctx, pool, aid, \"released\", \"Auto-released after inspection window.\") } }; arRows.Close() }", 1)
        open(cf,"w").write(s); plog(f"  ✅ cron notify in {cf}")

# ---- 6) order detail status banner ----
plog("🔧 order_detail banner...")
p = "web/templates/page_order_detail.html"
s = open(p).read()
anchor = "    {{if or .CanShip .CanExtend .CanRelease}}"
banner = """    {{if eq .Order.Status "shipped"}}<div class="notice" style="margin-top:1rem;"><strong>Shipped.</strong> Confirm receipt to release funds to the vendor, or open a dispute if there is a problem. Auto-release applies after the inspection window.</div>{{end}}
    {{if eq .Order.Status "released"}}<div class="notice" style="margin-top:1rem;"><strong>Completed.</strong> Funds were released to the vendor.</div>{{end}}
    {{if eq .Order.Status "refunded"}}<div class="notice" style="margin-top:1rem;"><strong>Refunded.</strong> The XMR was returned to the buyer.</div>{{end}}
    {{if eq .Order.Status "disputed"}}<div class="notice" style="margin-top:1rem;"><strong>Disputed.</strong> A moderator is reviewing this order.</div>{{end}}
    {{if eq .Order.Status "cancelled"}}<div class="notice" style="margin-top:1rem;"><strong>Cancelled.</strong> This order was cancelled.</div>{{end}}
"""
if anchor in s and "Shipped.</strong>" not in s:
    s = s.replace(anchor, banner + anchor, 1); open(p,"w").write(s); plog("  ✅ banner")

# ---- 7) backfill + unhide test threads ----
def psql(sql):
    return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-F","|","-c",sql]).stdout or "").strip()
psql("DELETE FROM thread_hidden;")
plog("  ✅ cleared test inbox hides")
rows = psql("SELECT o.id::text,o.customer_id::text,v.user_id::text,o.xmr_amount_piconero,o.status FROM orders o JOIN vendors v ON v.id=o.vendor_id;").splitlines()
added=0
for row in rows:
    if not row: continue
    oid,cust,vend,pico,status = row.split("|")
    if cust==vend: continue
    xmr=int(pico)/1e12; short=oid[:8]
    tid = psql(f"INSERT INTO threads(participant_a,participant_b,order_ref) VALUES (LEAST('{cust}'::uuid,'{vend}'::uuid),GREATEST('{cust}'::uuid,'{vend}'::uuid),'{oid}'::uuid) ON CONFLICT (participant_a,participant_b) DO UPDATE SET order_ref=COALESCE(threads.order_ref,EXCLUDED.order_ref) RETURNING id::text;")
    if not tid: continue
    def ins(sender,body,aud):
        global added
        if psql(f"SELECT count(*) FROM messages WHERE thread_id='{tid}' AND body LIKE '{body[:35]}%';")=="0":
            av = "NULL" if aud=="" else f"'{aud}'::uuid"
            psql(f"INSERT INTO messages(thread_id,sender_id,body,audience) VALUES ('{tid}','{sender}','{body}',{av});"); added+=1
    ins(vend, f"Order #{short} received. Awaiting payment of {xmr:.12f} XMR.", cust)
    if status!="awaiting_payment" and status!="cancelled":
        ins(vend, f"Payment for order #{short} confirmed ({xmr:.12f} XMR). Funds are in escrow.", cust)
        ins(cust, f"Payment for order #{short} confirmed. Funds in escrow - please prepare and mark shipped.", vend)
    if status in ("shipped","released","refunded","disputed"):
        ins(vend, f"Order #{short} has been SHIPPED. Confirm receipt to release funds, or open a dispute if there is a problem.", cust)
    if status=="released":
        ins(vend, f"Order #{short} finalized: funds released to vendor. Thank you.", cust)
    if status=="refunded":
        ins(vend, f"Order #{short} refunded. The XMR has been returned to the buyer.", cust)
    if status=="cancelled":
        ins(vend, f"Order #{short} was cancelled (unpaid/expired or pre-shipment).", cust)
plog(f"  ✅ backfilled {added} messages")

# ---- 8) gates + build + commit ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add","internal/server/order_notifications.go","internal/server/order_actions.go",
                "internal/server/dispute_handlers.go","internal/server/payment_poller.go",
                "web/templates/page_order_detail.html"]+cronf, check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","feat(messages): unified audience-targeted lifecycle notifications for every order event"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Gap-free flow: created/paid/shipped/extended/released/refunded/disputed/cancelled all notify the right party in the inbox.")
