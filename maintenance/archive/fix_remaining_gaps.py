#!/usr/bin/env python3
"""Fix remaining logical gaps: messaging friction, role-aware orders, order detail UI, real wallet ledger, and admin withdrawals."""
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

def gates(label):
    plog(f"🧪 {label}...")
    for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
        g = run(c)
        if g.returncode != 0:
            plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    d = run(["docker","compose","build","app"])
    if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
    subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
    plog("  ✅ gates pass")

def commit_push(msg, paths):
    for p in paths: subprocess.run(["git","add",p], check=True)
    if run(["git","diff","--cached","--quiet"]).returncode == 0:
        plog("  ℹ️  nothing to commit"); return
    subprocess.run(["git","commit","-m",msg], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

# ==================================================================
# 1. MESSAGING: Add friction to replies (prevent spam)
# ==================================================================
plog("\n=== 1. Messaging: Add friction to replies ===")
msg_path = "internal/server/messaging_handlers.go"
with open(msg_path) as f:
    code = f.read()

# Find handleMessageReply and inject requireFriction
old_reply = '''func (a *App) handleMessageReply(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	tid, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	mine, err := ThreadParticipant(r.Context(), pool, tid, uid)
	if err != nil || !mine {
		http.NotFound(w, r)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
		return
	}'''

new_reply = '''func (a *App) handleMessageReply(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	tid, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	mine, err := ThreadParticipant(r.Context(), pool, tid, uid)
	if err != nil || !mine {
		http.NotFound(w, r)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "message") {
		http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
		return
	}'''

if old_reply in code:
    code = code.replace(old_reply, new_reply, 1)
    with open(msg_path, "w") as f:
        f.write(code)
    plog("  ✅ Added requireFriction to handleMessageReply")
else:
    plog("  ℹ️  Messaging handler already patched or format differs")

# ==================================================================
# 2. ORDERS: Role-aware list + Detail handler (Full Overwrite)
# ==================================================================
plog("\n=== 2. Orders: Role-aware list + Detail handler ===")
open("internal/server/orders_page.go", "w").write(r'''package server

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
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
	CustomerName     string // Populated for vendor view
	ShopName         string // Populated for customer view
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

type OrderDetailData struct {
	AuthData
	Order      OrderView
	IsVendor   bool
	CanExtend  bool
	CanRelease bool
	CanShip    bool
}

func fmtCreated(v interface{}) string {
	cs := fmt.Sprintf("%v", v)
	if len(cs) > 16 { cs = cs[:16] }
	return cs
}

func attachItems(ctx context.Context, pool *pgxpool.Pool, out []OrderView) {
	for i := range out {
		oid, ok := parseUUID(out[i].IDStr)
		if !ok { continue }
		irows, err := pool.Query(ctx, `SELECT product_title, qty, unit_price_usd_cents FROM order_items WHERE order_id=$1 ORDER BY id`, oid)
		if err != nil { continue }
		for irows.Next() {
			var it OrderItemView
			if err := irows.Scan(&it.Title, &it.Qty, &it.PriceUSDCents); err == nil {
				out[i].Items = append(out[i].Items, it)
			}
		}
		irows.Close()
	}
}

func ListCustomerOrders(ctx context.Context, pool *pgxpool.Pool, customerID pgtype.UUID) ([]OrderView, error) {
	rows, err := pool.Query(ctx, `
		SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(v.shop_name,''), COALESCE(s.title,''), o.created_at
		FROM orders o
		LEFT JOIN vendors v ON v.id = o.vendor_id
		LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		WHERE o.customer_id = $1 ORDER BY o.created_at DESC`, customerID)
	if err != nil { return nil, fmt.Errorf("server: list customer orders: %w", err) }
	defer rows.Close()
	var out []OrderView
	for rows.Next() {
		var o OrderView; var id pgtype.UUID; var created interface{}
		if err := rows.Scan(&id, &o.Status, &o.TotalUSDCents, &o.ShippingUSDCents, &o.XmrPiconero,
			&o.XmrAddress, &o.XmrPaymentID, &o.ShopName, &o.ShippingTitle, &created); err != nil {
			return nil, fmt.Errorf("server: scan order: %w", err)
		}
		o.IDStr, o.CreatedAt = uuidString(id), fmtCreated(created)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil { return nil, err }
	attachItems(ctx, pool, out)
	return out, nil
}

func ListVendorOrders(ctx context.Context, pool *pgxpool.Pool, userID pgtype.UUID) ([]OrderView, error) {
	rows, err := pool.Query(ctx, `
		SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(cu.username,''), COALESCE(s.title,''), o.created_at
		FROM orders o
		JOIN vendors v ON v.id = o.vendor_id
		LEFT JOIN users cu ON cu.id = o.customer_id
		LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		WHERE v.user_id = $1 ORDER BY o.created_at DESC`, userID)
	if err != nil { return nil, fmt.Errorf("server: list vendor orders: %w", err) }
	defer rows.Close()
	var out []OrderView
	for rows.Next() {
		var o OrderView; var id pgtype.UUID; var created interface{}
		if err := rows.Scan(&id, &o.Status, &o.TotalUSDCents, &o.ShippingUSDCents, &o.XmrPiconero,
			&o.XmrAddress, &o.XmrPaymentID, &o.CustomerName, &o.ShippingTitle, &created); err != nil {
			return nil, fmt.Errorf("server: scan vendor order: %w", err)
		}
		o.IDStr, o.CreatedAt = uuidString(id), fmtCreated(created)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil { return nil, err }
	attachItems(ctx, pool, out)
	return out, nil
}

func GetOrderDetail(ctx context.Context, pool *pgxpool.Pool, orderID, viewerID pgtype.UUID, isVendor bool) (*OrderView, error) {
	var q string
	if isVendor {
		q = `SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(cu.username,''), COALESCE(s.title,''), o.created_at
		    FROM orders o JOIN vendors v ON v.id = o.vendor_id
		    LEFT JOIN users cu ON cu.id = o.customer_id
		    LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		    WHERE o.id=$1 AND v.user_id=$2`
	} else {
		q = `SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(v.shop_name,''), COALESCE(s.title,''), o.created_at
		    FROM orders o LEFT JOIN vendors v ON v.id = o.vendor_id
		    LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		    WHERE o.id=$1 AND o.customer_id=$2`
	}
	var o OrderView; var id pgtype.UUID; var created interface{}
	err := pool.QueryRow(ctx, q, orderID, viewerID).Scan(&id, &o.Status, &o.TotalUSDCents, &o.ShippingUSDCents, &o.XmrPiconero,
		&o.XmrAddress, &o.XmrPaymentID, &o.CustomerName, &o.ShippingTitle, &created)
	if err != nil { return nil, err }
	o.IDStr, o.CreatedAt = uuidString(id), fmtCreated(created)
	
	irows, err := pool.Query(ctx, `SELECT product_title, qty, unit_price_usd_cents FROM order_items WHERE order_id=$1 ORDER BY id`, id)
	if err == nil {
		for irows.Next() {
			var it OrderItemView
			if err := irows.Scan(&it.Title, &it.Qty, &it.PriceUSDCents); err == nil {
				o.Items = append(o.Items, it)
			}
		}
		irows.Close()
	}
	if !isVendor { o.ShopName = o.CustomerName; o.CustomerName = "" }
	return &o, nil
}

func (a *App) renderOrdersPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	role := CurrentRole(ctx, a.sm)
	data := OrdersData{AuthData: a.baseData(r)}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if cuid, ok := parseUUID(uid); ok {
			var orders []OrderView; var err error
			if role == "vendor" || role == "admin" {
				data.IsVendorView = true
				orders, err = ListVendorOrders(ctx, pool, cuid)
			} else {
				orders, err = ListCustomerOrders(ctx, pool, cuid)
			}
			if err != nil { log.Printf("server: list orders failed: %v", sanitizedErr(err)) } else { data.Orders = orders }
		}
	}
	a.renderAs(w, "orders", http.StatusOK, data)
}

func (a *App) handleOrderDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	role := CurrentRole(ctx, a.sm)
	isVendor := role == "vendor" || role == "admin"
	
	data := OrderDetailData{AuthData: a.baseData(r), IsVendor: isVendor}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok { writeGenericError(w); return }
	
	cuid, ok := parseUUID(uid)
	if !ok { http.Redirect(w, r, "/login", http.StatusSeeOther); return }
	
	oid, err := parseUUIDParam(r, "id")
	if err != nil { http.NotFound(w, r); return }
	
	order, err := GetOrderDetail(ctx, pool, oid, cuid, isVendor)
	if err != nil { http.NotFound(w, r); return }
	data.Order = *order
	
	if isVendor && order.Status == "in_escrow" { data.CanShip = true }
	if !isVendor && order.Status == "shipped" {
		data.CanRelease = true
		var extended bool
		_ = pool.QueryRow(ctx, `SELECT extended FROM orders WHERE id=$1`, oid).Scan(&extended)
		data.CanExtend = !extended
	}
	
	a.renderAs(w, "order_detail", http.StatusOK, data)
}

func (a *App) registerOrderRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodGet, "/orders", anyUser(http.HandlerFunc(a.renderOrdersPage)))
	r.Method(http.MethodGet, "/orders/{id}", anyUser(http.HandlerFunc(a.handleOrderDetail)))
}
''')
plog("  ✅ orders_page.go overwritten with role-aware logic + detail handler")

# ==================================================================
# 3. ORDER DETAIL TEMPLATE
# ==================================================================
plog("\n=== 3. Order Detail Template ===")
open("web/templates/page_order_detail.html", "w").write('''{{template "layout" .}}
{{define "title"}}Order {{.Order.IDStr}} · OnionShop{{end}}
{{define "body"}}
<section class="auth-layout">
  <div class="auth-intro">
    <p class="eyebrow">Account</p>
    <h1>Order Details</h1>
  </div>
  
  <div class="auth-card">
    <div style="display:flex; justify-content:space-between; flex-wrap:wrap; gap:.5rem; margin-bottom:1rem;">
      <h2 style="margin:0;">Order #{{.Order.IDStr}}</h2>
      <span class="badge {{if eq .Order.Status "awaiting_payment"}}badge-muted{{else}}badge-success{{end}}">{{.Order.Status}}</span>
    </div>
    
    <p class="muted">{{if .IsVendor}}Customer: {{.Order.CustomerName}}{{else}}Vendor: {{.Order.ShopName}}{{end}}{{if .Order.ShippingTitle}} · Shipping: {{.Order.ShippingTitle}}{{end}}</p>
    <p class="muted">Placed: {{.Order.CreatedAt}}</p>

    <table class="data-table" style="margin: 1rem 0;">
      <tbody>
        {{range .Order.Items}}
        <tr><td>{{.Title}} <span class="text-muted">(x{{.Qty}})</span></td><td style="text-align: right;">{{fmtFiat (mul .PriceUSDCents .Qty) $.PreferredCurrency}}</td></tr>
        {{end}}
        <tr><td>Shipping</td><td style="text-align: right;">{{fmtFiat .Order.ShippingUSDCents $.PreferredCurrency}}</td></tr>
        <tr style="font-weight: bold;"><td>Total</td><td style="text-align: right;">{{fmtFiat .Order.TotalUSDCents $.PreferredCurrency}}</td></tr>
      </tbody>
    </table>

    {{if eq .Order.Status "awaiting_payment"}}
      <div class="notice" style="margin-top: 1rem;">
        <strong>Payment required</strong><br>
        Send exactly <strong>{{fmtXMR .Order.XmrPiconero}} XMR</strong> to:<br>
        <code style="word-break: break-all; display:block; margin:.5rem 0; padding:.5rem; background:var(--surface);">{{.Order.XmrAddress}}</code>
        {{if .Order.XmrPaymentID}}<span class="muted">Payment reference: {{.Order.XmrPaymentID}}</span><br>{{end}}
        <a href="/messages/start?order={{.Order.IDStr}}" class="button secondary" style="margin-top:.5rem; display:inline-block;">Message vendor about this order</a>
      </div>
    {{end}}

    {{if or .CanShip .CanExtend .CanRelease}}
    <div style="margin-top:2rem; border-top: 1px solid var(--line); padding-top: 1.5rem;">
      <h3>Actions</h3>
      {{if .CanShip}}
        <form method="post" action="/orders/{{.Order.IDStr}}/ship" autocomplete="off" style="margin-bottom:1rem;">
          {{template "friction" .}}
          <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
          <label for="shipping_note">Shipping note (optional)</label>
          <textarea id="shipping_note" name="shipping_note" rows="3" maxlength="500"></textarea>
          <div class="form-actions"><button type="submit">Mark as Shipped</button></div>
        </form>
      {{end}}
      
      {{if .CanExtend}}
        <form method="post" action="/orders/{{.Order.IDStr}}/extend" style="margin-bottom:1rem;" autocomplete="off">
          {{template "friction" .}}
          <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
          <p class="muted">Extend escrow by 7 days (one-time only).</p>
          <div class="form-actions"><button type="submit" class="secondary">Extend Escrow (7 days)</button></div>
        </form>
      {{end}}
      
      {{if .CanRelease}}
        <form method="post" action="/orders/{{.Order.IDStr}}/release" autocomplete="off">
          {{template "friction" .}}
          <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
          <p class="muted">Release payment to vendor early.</p>
          <div class="form-actions"><button type="submit" class="button">Release Payment Now</button></div>
        </form>
      {{end}}
    </div>
    {{end}}
  </div>
  
  <div class="form-actions" style="justify-content: flex-start; margin-top: 1rem;">
    <a href="/orders" class="button secondary">Back to Orders</a>
  </div>
</section>
{{end}}
''')
plog("  ✅ page_order_detail.html overwritten with full state rendering + actions")

# ==================================================================
# 4. WALLET: Real balance + history
# ==================================================================
plog("\n=== 4. Wallet: Real balance + history ===")
open("web/templates/page_wallet.html", "w").write('''{{template "layout" .}}
{{define "title"}}Wallet · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Your Wallet</h1>
    {{if .VendorState}}<span class="badge badge-success">Approved Vendor</span>{{else}}<span class="badge badge-muted">Customer Account</span>{{end}}
  </div>

  {{if .VendorState}}
  <div class="admin-grid">
    <div class="stat-card">
      <div class="stat-label">Available Balance</div>
      <div class="stat-value">{{fmtXMR .BalancePiconero}} XMR</div>
    </div>
    <div class="stat-card">
      <div class="stat-label">Pending in Escrow</div>
      <div class="stat-value">{{fmtXMR .PendingPiconero}} XMR</div>
    </div>
  </div>

  <div class="auth-card" style="margin: 2rem 0;">
    <h2>Ledger History</h2>
    {{if .History}}
    <table class="data-table">
      <thead><tr><th>When</th><th>Memo</th><th>Direction</th><th>Amount</th></tr></thead>
      <tbody>
      {{range .History}}
      <tr><td>{{.CreatedAt}}</td><td>{{.Memo}}</td><td>{{.Direction}}</td><td>{{fmtXMR .Amount}} XMR</td></tr>
      {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="muted">No ledger entries yet. Balances update when orders release from escrow.</p>
    {{end}}
  </div>

  <div class="auth-card" style="max-width:600px;">
    <h2>Request Withdrawal</h2>
    <p class="lede" style="font-size:.9rem; margin-bottom:1rem;">
      Withdrawals are subject to a 24–48 hour mandatory delay and admin review.
    </p>
    <form method="post" action="/wallet/withdraw" autocomplete="off">
      {{template "friction" .}}
      <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
      <label for="amount_xmr">Amount (XMR)</label>
      <input id="amount_xmr" name="amount_xmr" type="text" inputmode="decimal" placeholder="0.000000000000" required>
      <label for="xmr_address">Destination Monero Address</label>
      <input id="xmr_address" name="xmr_address" type="text" placeholder="4..." required>
      <div class="form-actions"><button type="submit">Submit Withdrawal Request</button></div>
    </form>
  </div>
  {{else}}
  <div class="notice" style="margin-top:2rem;">
    <strong>Note:</strong> Vendor earnings appear here once your shop is approved and orders release from escrow.
    {{if not .IsVendor}}<a href="/vendor/apply">Apply to become a vendor</a>{{end}} to access this feature.
  </div>
  {{end}}
</section>
{{end}}
''')
plog("  ✅ page_wallet.html overwritten to use real ledger data")

# ==================================================================
# 5. ADMIN WITHDRAWALS: Ensure handler and template are aligned
# ==================================================================
plog("\n=== 5. Admin Withdrawals ===")
wh_path = "internal/server/withdrawal_handlers.go"
with open(wh_path) as f:
    code = f.read()

# Ensure pgxpool and time are imported
if '"time"' not in code:
    code = code.replace('import (', 'import (\n\t"time"')
if '"github.com/jackc/pgx/v5/pgxpool"' not in code:
    code = code.replace('import (', 'import (\n\t"github.com/jackc/pgx/v5/pgxpool"')

# Ensure the real handler is present
if "type AdminWithdrawalView struct" not in code:
    old_handler = '''func (a *App) handleAdminWithdrawals(w http.ResponseWriter, r *http.Request) {
	// Admin view for pending withdrawals
	data := a.baseData(r)
	a.render(w, "admin_withdrawals", http.StatusOK, data)
}'''
    new_handler = '''type AdminWithdrawalView struct {
	IDStr      string
	VendorName string
	AmountPico int64
	XmrAddress string
	Status     string
	CreatedAt  string
}

type AdminWithdrawalsData struct {
	AuthData
	Withdrawals []AdminWithdrawalView
	Error       string
}

func (a *App) handleAdminWithdrawals(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	data := AdminWithdrawalsData{AuthData: a.baseData(r)}
	
	rows, err := pool.Query(r.Context(), `
		SELECT w.id, u.username, w.amount_piconero, w.xmr_address, w.status, w.created_at
		FROM withdrawals w 
		JOIN vendors v ON v.id = w.vendor_id 
		JOIN users u ON u.id = v.user_id
		ORDER BY w.created_at DESC`)
	if err != nil {
		data.Error = "Could not load withdrawals"
	} else {
		defer rows.Close()
		for rows.Next() {
			var wd AdminWithdrawalView
			var id pgtype.UUID
			var created time.Time
			if err := rows.Scan(&id, &wd.VendorName, &wd.AmountPico, &wd.XmrAddress, &wd.Status, &created); err == nil {
				wd.IDStr = uuidString(id)
				wd.CreatedAt = created.Format("2006-01-02 15:04")
				data.Withdrawals = append(data.Withdrawals, wd)
			}
		}
	}
	a.renderAs(w, "admin_withdrawals", http.StatusOK, data)
}'''
    if old_handler in code:
        code = code.replace(old_handler, new_handler, 1)
        with open(wh_path, "w") as f:
            f.write(code)
        plog("  ✅ Updated handleAdminWithdrawals to fetch real data")

open("web/templates/page_admin_withdrawals.html", "w").write('''{{template "layout" .}}
{{define "title"}}Withdrawal Queue · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Withdrawal Requests</h1>
    <a href="/admin" class="btn-secondary">← Back to Dashboard</a>
  </div>

  {{if .Error}}
  <div class="flash" role="alert" style="border-color:var(--danger,#f87171); color:#fca5a5; margin-bottom:1rem;">{{.Error}}</div>
  {{end}}

  <div class="table-container" style="margin-top: 1.5rem;">
    <table class="data-table">
      <thead>
        <tr>
          <th>Vendor</th>
          <th>Amount (XMR)</th>
          <th>Destination Address</th>
          <th>Requested</th>
          <th>Status</th>
          <th>Actions</th>
        </tr>
      </thead>
      <tbody>
      {{if .Withdrawals}}
        {{range .Withdrawals}}
        <tr>
          <td><strong>{{.VendorName}}</strong></td>
          <td>{{fmtXMR .AmountPico}} XMR</td>
          <td><code style="word-break:break-all;">{{.XmrAddress}}</code></td>
          <td>{{.CreatedAt}}</td>
          <td><span class="badge {{if eq .Status "pending"}}badge-muted{{else if eq .Status "approved"}}badge-success{{else}}badge-danger{{end}}">{{.Status}}</span></td>
          <td>
            {{if eq .Status "pending"}}
            <form method="post" action="/admin/withdrawals/{{.IDStr}}/review" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <input type="hidden" name="status" value="approved">
              <button type="submit" class="button btn-sm">Approve</button>
            </form>
            <form method="post" action="/admin/withdrawals/{{.IDStr}}/review" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <input type="hidden" name="status" value="rejected">
              <button type="submit" class="btn-danger btn-sm">Reject</button>
            </form>
            {{else}}
            <span class="muted">Processed</span>
            {{end}}
          </td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="6" class="text-muted" style="text-align: center; padding: 2rem;">No withdrawal requests at this time.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')
plog("  ✅ page_admin_withdrawals.html overwritten")

# ==================================================================
# 6. ROUTER: Ensure order routes are registered
# ==================================================================
plog("\n=== 6. Router Registration ===")
rt_path = "internal/server/router.go"
with open(rt_path) as f:
    rt_code = f.read()

if "a.registerOrderRoutes(r)" not in rt_code:
    rt_code = rt_code.replace("a.registerVendorStatsRoutes(r)", "a.registerVendorStatsRoutes(r)\n\ta.registerOrderRoutes(r)", 1)
    with open(rt_path, "w") as f:
        f.write(rt_code)
    plog("  ✅ Added a.registerOrderRoutes(r) to router.go")
else:
    plog("  ℹ️  Order routes already registered")

# ==================================================================
# 7. GATES & COMMIT
# ==================================================================
gates("remaining gaps")
commit_push("feat(ui): messaging friction, role-aware orders, full order detail, real wallet ledger, admin withdrawal queue", 
            ["internal/server/messaging_handlers.go", "internal/server/orders_page.go", "internal/server/withdrawal_handlers.go", "internal/server/router.go",
             "web/templates/page_order_detail.html", "web/templates/page_wallet.html", "web/templates/page_admin_withdrawals.html"])

plog("\n✅ All remaining logical gaps closed!")
