#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- 0) capture the REAL error first (evidence, not guesswork) ----
plog("\n=== 0. Live container error (orders/render/panic) ===")
log = run(["docker","compose","logs","app","--tail","300"])
for ln in (log.stdout or "").splitlines() + (log.stderr or "").splitlines():
    if any(k in ln.lower() for k in ("orders","render","panic","template","500","undefined","nil")):
        plog("  | " + ln)

# ---- 1) orders_page.go: keep proven customer path, add correct vendor path ----
plog("\n=== 1. orders_page.go (role-aware) ===")
open("internal/server/orders_page.go","w").write(r'''package server

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type OrderItemView struct {
	Title         string
	Qty           int64
	PriceUSDCents int64
}

type OrderView struct {
	IDStr            string
	Status           string
	CustomerName     string // populated on the vendor view
	ShopName         string // populated on the customer view
	ShippingTitle    string
	XmrAddress       string
	XmrPaymentID     string
	CreatedAt        string
	TotalUSDCents    int64
	ShippingUSDCents int64
	XmrPiconero      int64
	Items            []OrderItemView
}

type OrdersData struct {
	AuthData
	Orders       []OrderView
	IsVendorView bool
}

func attachItems(ctx context.Context, pool *pgxpool.Pool, out []OrderView) {
	for i := range out {
		oid, ok := parseUUID(out[i].IDStr)
		if !ok {
			continue
		}
		irows, err := pool.Query(ctx, `SELECT product_title, qty, unit_price_usd_cents
		                               FROM order_items WHERE order_id=$1 ORDER BY id`, oid)
		if err != nil {
			continue
		}
		for irows.Next() {
			var it OrderItemView
			if err := irows.Scan(&it.Title, &it.Qty, &it.PriceUSDCents); err == nil {
				out[i].Items = append(out[i].Items, it)
			}
		}
		irows.Close()
	}
}

func fmtCreated(v interface{}) string {
	cs := fmt.Sprintf("%v", v)
	if len(cs) > 16 {
		cs = cs[:16]
	}
	return cs
}

// ListCustomerOrders: the proven buyer path (unchanged shape).
func ListCustomerOrders(ctx context.Context, pool *pgxpool.Pool, customerID pgtype.UUID) ([]OrderView, error) {
	rows, err := pool.Query(ctx, `
		SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(v.shop_name,''), COALESCE(s.title,''), o.created_at
		FROM orders o
		LEFT JOIN vendors v ON v.id = o.vendor_id
		LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		WHERE o.customer_id = $1
		ORDER BY o.created_at DESC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("server: list customer orders: %w", err)
	}
	defer rows.Close()
	var out []OrderView
	for rows.Next() {
		var o OrderView
		var id pgtype.UUID
		var created interface{}
		if err := rows.Scan(&id, &o.Status, &o.TotalUSDCents, &o.ShippingUSDCents, &o.XmrPiconero,
			&o.XmrAddress, &o.XmrPaymentID, &o.ShopName, &o.ShippingTitle, &created); err != nil {
			return nil, fmt.Errorf("server: scan order: %w", err)
		}
		o.IDStr = uuidString(id)
		o.CreatedAt = fmtCreated(created)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	attachItems(ctx, pool, out)
	return out, nil
}

// ListVendorOrders: incoming orders for the shop owned by this user.
// NOTE: filter on vendors.user_id (the login), NOT orders.vendor_id = user.
func ListVendorOrders(ctx context.Context, pool *pgxpool.Pool, userID pgtype.UUID) ([]OrderView, error) {
	rows, err := pool.Query(ctx, `
		SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(cu.username,''), COALESCE(s.title,''), o.created_at
		FROM orders o
		JOIN vendors v ON v.id = o.vendor_id
		LEFT JOIN users cu ON cu.id = o.customer_id
		LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		WHERE v.user_id = $1
		ORDER BY o.created_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("server: list vendor orders: %w", err)
	}
	defer rows.Close()
	var out []OrderView
	for rows.Next() {
		var o OrderView
		var id pgtype.UUID
		var created interface{}
		if err := rows.Scan(&id, &o.Status, &o.TotalUSDCents, &o.ShippingUSDCents, &o.XmrPiconero,
			&o.XmrAddress, &o.XmrPaymentID, &o.CustomerName, &o.ShippingTitle, &created); err != nil {
			return nil, fmt.Errorf("server: scan vendor order: %w", err)
		}
		o.IDStr = uuidString(id)
		o.CreatedAt = fmtCreated(created)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	attachItems(ctx, pool, out)
	return out, nil
}

func (a *App) renderOrdersPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	role := CurrentRole(ctx, a.sm)
	data := OrdersData{AuthData: a.baseData(r)}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if cuid, ok := parseUUID(uid); ok {
			var orders []OrderView
			var err error
			if role == "vendor" || role == "admin" {
				data.IsVendorView = true
				orders, err = ListVendorOrders(ctx, pool, cuid)
			} else {
				orders, err = ListCustomerOrders(ctx, pool, cuid)
			}
			if err != nil {
				log.Printf("server: list orders failed: %v", sanitizedErr(err))
			} else {
				data.Orders = orders
			}
		}
	}
	a.renderAs(w, "orders", http.StatusOK, data)
}
''')
plog("  ✅ orders_page.go written (customer path preserved, vendor path corrected)")

# ---- 2) template: role-aware label + empty state ----
plog("\n=== 2. page_orders.html ===")
open("web/templates/page_orders.html","w").write('''{{template "layout" .}}
{{define "title"}}Orders · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>{{if .IsVendorView}}Incoming Orders{{else}}Order History{{end}}</h1>
    <a href="/" class="btn-secondary">← Browse Marketplace</a>
  </div>

  {{if not .Orders}}
    <div class="empty-state">
      {{if .IsVendorView}}<p>No incoming orders yet. New purchases will appear here.</p>{{else}}<p>You have no orders yet. <a href="/">Browse the marketplace</a> to get started.</p>{{end}}
    </div>
  {{else}}
    {{range .Orders}}
    <div class="auth-card" style="margin-bottom: 1.25rem;">
      <div style="display:flex; justify-content:space-between; flex-wrap:wrap; gap:.5rem;">
        <p class="eyebrow">Order {{.IDStr}} · {{.CreatedAt}}</p>
        <span class="badge {{if eq .Status "awaiting_payment"}}badge-muted{{else}}badge-success{{end}}">{{.Status}}</span>
      </div>
      <p class="muted">{{if $.IsVendorView}}Customer: {{.CustomerName}}{{else}}Vendor: {{.ShopName}}{{end}}{{if .ShippingTitle}} · Shipping: {{.ShippingTitle}}{{end}}</p>
      <table class="data-table" style="font-size: 0.9rem;">
        <tbody>
          {{range .Items}}
          <tr>
            <td>{{.Title}} <span class="text-muted">(x{{.Qty}})</span></td>
            <td style="text-align: right;">{{fmtFiat (mul .PriceUSDCents .Qty) $.PreferredCurrency}}</td>
          </tr>
          {{end}}
          <tr><td>Shipping</td><td style="text-align: right;">{{fmtFiat .ShippingUSDCents $.PreferredCurrency}}</td></tr>
          <tr style="font-weight: bold;"><td>Total</td><td style="text-align: right;">{{fmtFiat .TotalUSDCents $.PreferredCurrency}}</td></tr>
        </tbody>
      </table>
      {{if not $.IsVendorView}}
        {{if eq .Status "awaiting_payment"}}
        <div class="notice" style="margin-top: .75rem;">
          <strong>Payment required</strong><br>
          Send exactly <strong>{{fmtXMR .XmrPiconero}} XMR</strong> to:<br>
          <code style="word-break: break-all;">{{.XmrAddress}}</code>
          {{if .XmrPaymentID}}<br><span class="muted">Payment reference: {{.XmrPaymentID}}</span>{{end}}
          <br><a href="/messages/start?order={{.IDStr}}">Message vendor about this order</a>
        </div>
        {{end}}
      {{else}}
        <div class="form-actions" style="margin-top: .75rem;">
          <a href="/orders/{{.IDStr}}" class="button">Manage Order</a>
          <a href="/messages/start?order={{.IDStr}}" class="btn-secondary">Message buyer</a>
        </div>
      {{end}}
    </div>
    {{end}}
  {{end}}
</section>
{{end}}
''')
plog("  ✅ template written (Customer/Vendor label + per-role actions)")

# ---- 3) gates ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass, restarted")

# ---- 4) commit + push ----
plog("\n📦 Commit + push...")
subprocess.run(["git","add","internal/server/orders_page.go","web/templates/page_orders.html"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(orders): role-aware listing (vendor sees incoming orders by vendors.user_id; buyer path preserved)"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

# ---- 5) re-dump logs to confirm no render error ----
plog("\n=== 5. Post-deploy logs (orders/render) ===")
log2 = run(["docker","compose","logs","app","--tail","120"])
hit = False
for ln in (log2.stdout or "").splitlines() + (log2.stderr or "").splitlines():
    if any(k in ln.lower() for k in ("render","panic","undefined")):
        plog("  | " + ln); hit = True
if not hit:
    plog("  ✅ no render/panic errors logged after restart")

plog("\n✅ Done. Reload /orders as buyer, then as vendor.")
