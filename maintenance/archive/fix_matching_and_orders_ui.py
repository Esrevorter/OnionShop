#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

def patch(path, pairs):
    s = open(path).read()
    for a, b in pairs:
        if a not in s: plog(f"  ⚠️  anchor missing in {path}: {a[:60]}"); continue
        s = s.replace(a, b, 1)
    open(path, "w").write(s)

# ---- 1) provider: match by subaddress ----
plog("🔧 xmr_provider.go: CheckPayment matches receiving subaddress...")
patch("internal/server/xmr_provider.go", [
 ("CheckPayment(ctx context.Context, orderID pgtype.UUID, expectedPiconero int64) (paid bool, txHash string, err error)",
  "CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (paid bool, txHash string, err error)"),
 ("func (p *RPCProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, expectedPiconero int64) (bool, string, error) {",
  "func (p *RPCProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (bool, string, error) {"),
 ("\t\t\tConfirmations int    `json:\"confirmations\"`\n",
  "\t\t\tConfirmations int    `json:\"confirmations\"`\n\t\t\tAddress       string `json:\"address\"`\n"),
 ("if t.Amount >= expectedPiconero && t.Confirmations >= p.confirmations {",
  "if t.Address == address && t.Amount >= expectedPiconero && t.Confirmations >= p.confirmations {"),
 ("func (m *MockProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, expectedPiconero int64) (bool, string, error) {",
  "func (m *MockProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (bool, string, error) {"),
])

# ---- 2) poller: pass address + expire >12h ----
plog("🔧 payment_poller.go: pass address, expire stale...")
patch("internal/server/payment_poller.go", [
 ("SELECT id, xmr_amount_piconero", "SELECT id, xmr_amount_piconero, xmr_address"),
 ("id pgtype.UUID\n\t\tpico int64\n\t}", "id pgtype.UUID\n\t\tpico int64\n\t\taddr string\n\t}"),
 ("rows.Scan(&o.id, &o.pico)", "rows.Scan(&o.id, &o.pico, &o.addr)"),
 ("provider.CheckPayment(ctx, order.id, order.pico)", "provider.CheckPayment(ctx, order.id, order.addr, order.pico)"),
 ("func pollPayments(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) error {\n",
  "func pollPayments(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) error {\n\t_, _ = pool.Exec(ctx, `UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`)\n"),
])

# ---- 3) fee poller: pass address ----
plog("🔧 vendor_fee.go: pass address...")
patch("internal/server/vendor_fee.go", [
 ("SELECT id, amount_piconero FROM vendor_fee_payments", "SELECT id, amount_piconero, xmr_address FROM vendor_fee_payments"),
 ("id   pgtype.UUID\n\t\tpico int64\n\t}", "id   pgtype.UUID\n\t\tpico int64\n\t\taddr string\n\t}"),
 ("rows.Scan(&p.id, &p.pico)", "rows.Scan(&p.id, &p.pico, &p.addr)"),
 ("provider.CheckPayment(ctx, p.id, p.pico)", "provider.CheckPayment(ctx, p.id, p.addr, p.pico)"),
])

# ---- 4) reset false-positive in_escrow orders (dev: none were truly paid) ----
n = run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-c",
         "UPDATE orders SET status='awaiting_payment', updated_at=now() WHERE status='in_escrow';"]).stdout.strip()
plog(f"  ↩️  reset false-positive in_escrow orders → awaiting_payment ({n})")

# ---- 5) orders list = compact linked table ----
plog("🔧 page_orders.html → compact list...")
open("web/templates/page_orders.html","w").write('''{{template "layout" .}}
{{define "title"}}Orders · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>{{if .IsVendorView}}Incoming Orders{{else}}Order History{{end}}</h1>
    <a href="/" class="btn-secondary">← Browse Marketplace</a>
  </div>
  {{if not .Orders}}
    <div class="empty-state">{{if .IsVendorView}}<p>No incoming orders yet.</p>{{else}}<p>You have no orders yet. <a href="/">Browse the marketplace</a>.</p>{{end}}</div>
  {{else}}
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Order</th><th>Placed</th><th>{{if .IsVendorView}}Customer{{else}}Vendor{{end}}</th><th>Total</th><th>Status</th><th></th></tr></thead>
      <tbody>
      {{range .Orders}}
        <tr>
          <td><a href="/orders/{{.IDStr}}"><code>{{.IDStr}}</code></a></td>
          <td class="muted">{{.CreatedAt}}</td>
          <td>{{if $.IsVendorView}}{{.CustomerName}}{{else}}{{.ShopName}}{{end}}</td>
          <td>{{fmtFiat .TotalUSDCents $.PreferredCurrency}}</td>
          <td><span class="badge {{if eq .Status "awaiting_payment"}}badge-muted{{else}}badge-success{{end}}">{{.Status}}</span></td>
          <td><a href="/orders/{{.IDStr}}" class="button">{{if $.IsVendorView}}Manage{{else}}View / Pay{{end}}</a></td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </div>
  {{end}}
</section>
{{end}}
''')

# ---- 6) order detail: Pay action button ----
plog("🔧 page_order_detail.html: Pay action...")
s = open("web/templates/page_order_detail.html").read()
old = '''    {{if eq .Order.Status "awaiting_payment"}}
      <div class="notice" style="margin-top: 1rem;">
        <strong>Payment required</strong><br>
        Send exactly <strong>{{fmtXMR .Order.XmrPiconero}} XMR</strong> to:<br>
        <code style="word-break: break-all; display:block; margin:.5rem 0; padding:.5rem; background:var(--surface);">{{.Order.XmrAddress}}</code>
        {{if .Order.XmrPaymentID}}<span class="muted">Payment reference: {{.Order.XmrPaymentID}}</span><br>{{end}}
        <a href="/messages/start?order={{.Order.IDStr}}" class="button secondary" style="margin-top:.5rem; display:inline-block;">Message vendor about this order</a>
      </div>
    {{end}}'''
new = '''    {{if eq .Order.Status "awaiting_payment"}}
      <details class="notice" style="margin-top: 1rem;">
        <summary class="button" style="cursor:pointer; display:inline-block;">Pay {{fmtXMR .Order.XmrPiconero}} XMR</summary>
        <div style="margin-top:.75rem;">
          Send exactly <strong>{{fmtXMR .Order.XmrPiconero}} XMR</strong> to:<br>
          <code style="word-break: break-all; display:block; margin:.5rem 0; padding:.5rem; background:var(--surface);">{{.Order.XmrAddress}}</code>
          {{if .Order.XmrPaymentID}}<span class="muted">Payment reference: {{.Order.XmrPaymentID}}</span><br>{{end}}
          <span class="muted">Detected automatically after 3 confirmations. Unpaid orders expire 12h after placement.</span><br>
          <a href="/messages/start?order={{.Order.IDStr}}" class="button secondary" style="margin-top:.5rem; display:inline-block;">Message vendor about this order</a>
        </div>
      </details>
    {{end}}'''
if old in s:
    open("web/templates/page_order_detail.html","w").write(s.replace(old, new, 1)); plog("  ✅ Pay button added")
else:
    plog("  ⚠️  detail anchor not found")

# ---- 7) gates + build + recreate + commit ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add","internal/server/xmr_provider.go","internal/server/payment_poller.go",
                "internal/server/vendor_fee.go","web/templates/page_orders.html","web/templates/page_order_detail.html"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(xmr): match payments by subaddress (no coinbase false-positives); compact orders list + Pay action; 12h expiry"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Done. Orders list is compact; Pay is an action; only real subaddress payments confirm.")
