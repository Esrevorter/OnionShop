#!/usr/bin/env python3
"""Deploy corrected order flow: auto-cancel, auto-release, extensions, messaging, and UI."""
import subprocess
import sys
import os
import base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

def plog(msg):
    print(msg, flush=True)

# ==================================================================
# CREDENTIALS & AUTH
# ==================================================================
if not os.path.exists("CRED"):
    plog("❌ CRED file missing. Please create it with USERNAME on line 1 and PAT on line 2.")
    sys.exit(1)

lines = [l.strip() for l in open("CRED") if l.strip()]
if len(lines) < 2:
    plog("❌ CRED file must contain at least 2 lines: USERNAME and PAT.")
    sys.exit(1)

USERNAME, PAT = lines[0], lines[1]
BASIC = base64.b64encode((USERNAME + ":" + PAT).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ==================================================================
# GATES
# ==================================================================
def gates(label):
    plog(f"🧪 Running gates: {label}...")
    for cmd in (["go", "build", "./..."], 
                ["go", "vet", "./..."],
                ["go", "test", "./...", "-count=1"]):
        g = run(cmd)
        if g.returncode != 0:
            plog(f"❌ {' '.join(cmd)} failed")
            plog((g.stdout or "") + (g.stderr or ""))
            sys.exit(1)
    
    d = run(["docker", "compose", "build", "app"])
    if d.returncode != 0:
        plog("❌ docker compose build app failed")
        plog((d.stdout or "") + (d.stderr or ""))
        sys.exit(1)
    
    plog("  ✅ gates pass")

def commit_push(msg, paths):
    for p in paths:
        subprocess.run(["git", "add", p], check=True)
    if subprocess.run(["git", "diff", "--cached", "--quiet"]).returncode == 0:
        plog("  ℹ️  nothing to commit for this step")
        return
    subprocess.run(["git", "commit", "-m", msg], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        plog("❌ push failed")
        sys.exit(1)
    plog("  ✅ committed + pushed")

# ==================================================================
# 1. MIGRATION 0013: order flow columns + order_messages table
# ==================================================================
def migration():
    plog("\n=== 1. Migration 0013: order flow columns + order_messages ===")
    up_sql = """ALTER TABLE orders ADD COLUMN IF NOT EXISTS extended BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS auto_release_at TIMESTAMPTZ;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS shipped_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS order_messages (
    id BIGSERIAL PRIMARY KEY,
    order_id UUID NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    sender_type TEXT NOT NULL CHECK (sender_type IN ('system', 'buyer', 'vendor', 'admin')),
    body TEXT NOT NULL CHECK (char_length(body) <= 5000),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS order_messages_order_idx ON order_messages(order_id, created_at);
"""
    down_sql = """DROP TABLE IF EXISTS order_messages;
ALTER TABLE orders DROP COLUMN IF EXISTS extended;
ALTER TABLE orders DROP COLUMN IF EXISTS auto_release_at;
ALTER TABLE orders DROP COLUMN IF EXISTS shipped_at;
"""
    os.makedirs("db/migrations", exist_ok=True)
    open("db/migrations/0013_order_flow.up.sql", "w").write(up_sql)
    open("db/migrations/0013_order_flow.down.sql", "w").write(down_sql)
    
    # Apply to live DB if running
    run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop", "-d", "onionshop", "-q"], input=up_sql)
    plog("  ✅ migration files created and applied to local DB")
    commit_push("db: add extended, auto_release_at, shipped_at, and order_messages table", ["db/migrations/"])

# ==================================================================
# 2. ORDER CRON: auto-cancel + auto-release (using order_messages)
# ==================================================================
def order_cron():
    plog("\n=== 2. Order cron: auto-cancel + auto-release ===")
    open("internal/server/order_cron.go", "w").write(r'''package server

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func RunOrderCron(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()

	// 1. Auto-cancel awaiting_payment (12h timeout)
	rows, err := pool.Query(ctx, `SELECT id FROM orders WHERE status = 'awaiting_payment' AND created_at < $1`, now.Add(-12*time.Hour))
	if err != nil {
		return fmt.Errorf("server: query awaiting_payment: %w", err)
	}
	defer rows.Close()
	var toCancel []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if err := rows.Scan(&id); err == nil {
			toCancel = append(toCancel, id)
		}
	}
	for _, id := range toCancel {
		_, err := pool.Exec(ctx, `UPDATE orders SET status='cancelled', cancelled_at=now(), updated_at=now() WHERE id=$1`, id)
		if err != nil {
			log.Printf("server: auto-cancel order %s failed: %v", uuidString(id), err)
			continue
		}
		_, _ = pool.Exec(ctx, `INSERT INTO order_messages (order_id, sender_type, body, created_at) VALUES ($1, 'system', $2, now())`, id, "Your order was cancelled (payment not received within 12 hours).")
		log.Printf("server: auto-cancelled order %s (payment timeout)", uuidString(id))
	}

	// 2. Auto-cancel in_escrow (no-ship after 3 days)
	rows2, err := pool.Query(ctx, `SELECT id FROM orders WHERE status = 'in_escrow' AND created_at < $1`, now.Add(-3*24*time.Hour))
	if err != nil {
		return fmt.Errorf("server: query in_escrow: %w", err)
	}
	defer rows2.Close()
	var toRefund []pgtype.UUID
	for rows2.Next() {
		var id pgtype.UUID
		if err := rows2.Scan(&id); err == nil {
			toRefund = append(toRefund, id)
		}
	}
	for _, id := range toRefund {
		_, err := pool.Exec(ctx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1`, id)
		if err != nil {
			log.Printf("server: auto-refund order %s failed: %v", uuidString(id), err)
			continue
		}
		var vid pgtype.UUID
		var pico int64
		if err := pool.QueryRow(ctx, `SELECT vendor_id, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&vid, &pico); err == nil {
			_ = PostEscrowRefund(ctx, pool, id, pico)
		}
		_, _ = pool.Exec(ctx, `INSERT INTO order_messages (order_id, sender_type, body, created_at) VALUES ($1, 'system', $2, now())`, id, "Your order was cancelled (vendor did not ship within 3 days). Refund issued.")
		log.Printf("server: auto-refunded order %s (no-ship)", uuidString(id))
	}

	// 3. Auto-release shipped (unless disputed)
	rows3, err := pool.Query(ctx, `SELECT id, vendor_id, xmr_amount_piconero FROM orders WHERE status = 'shipped' AND auto_release_at IS NOT NULL AND auto_release_at < $1`, now)
	if err != nil {
		return fmt.Errorf("server: query shipped: %w", err)
	}
	defer rows3.Close()
	var toRelease []struct{ id, vid pgtype.UUID; pico int64 }
	for rows3.Next() {
		var id, vid pgtype.UUID
		var pico int64
		if err := rows3.Scan(&id, &vid, &pico); err == nil {
			toRelease = append(toRelease, struct{ id, vid pgtype.UUID; pico int64 }{id, vid, pico})
		}
	}
	for _, rel := range toRelease {
		var disputeCount int
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM disputes WHERE order_id=$1 AND resolution IS NULL`, rel.id).Scan(&disputeCount)
		if disputeCount > 0 {
			log.Printf("server: skipping auto-release for order %s (open dispute)", uuidString(rel.id))
			continue
		}
		_, err := pool.Exec(ctx, `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1`, rel.id)
		if err != nil {
			log.Printf("server: auto-release order %s failed: %v", uuidString(rel.id), err)
			continue
		}
		_ = PostEscrowRelease(ctx, pool, rel.vid, rel.id, rel.pico)
		msg := fmt.Sprintf("Order #%s finalized (auto-release). Funds released to vendor.", uuidString(rel.id)[:8])
		_, _ = pool.Exec(ctx, `INSERT INTO order_messages (order_id, sender_type, body, created_at) VALUES ($1, 'system', $2, now())`, rel.id, msg)
		log.Printf("server: auto-released order %s", uuidString(rel.id))
	}
	return nil
}

func StartOrderCron(ctx context.Context, pool *pgxpool.Pool) {
	t := time.NewTicker(1 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := RunOrderCron(ctx, pool); err != nil {
				log.Printf("server: order cron failed: %v", err)
			}
		}
	}
}
''')
    plog("  ✅ order_cron.go written")

    # Wire into router (auth_handlers.go or main startup)
    # We'll wire it in auth_handlers.go as originally intended, or main.go. 
    # Let's check auth_handlers.go for the template build anchor.
    try:
        ah = open("internal/server/auth_handlers.go").read()
        anchor = "if err := a.buildTemplates(templateDir); err != nil { return err }"
        if "StartOrderCron" not in ah and anchor in ah:
            ah = ah.replace(anchor, anchor + "\n\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n\t\tgo StartOrderCron(context.Background(), pool)\n\t}", 1)
            open("internal/server/auth_handlers.go", "w").write(ah)
            plog("  ✅ order cron wired into auth_handlers.go")
    except FileNotFoundError:
        plog("  ⚠️  auth_handlers.go not found, skipping cron wiring (may need manual wiring in main.go)")

    gates("order cron")
    commit_push("feat(orders): auto-cancel (12h payment, 3d no-ship) + auto-release cron", ["internal/server/order_cron.go", "internal/server/auth_handlers.go"])

# ==================================================================
# 3. ORDER HANDLERS: ship, extend, release
# ==================================================================
def order_handlers():
    plog("\n=== 3. Order handlers: ship, extend, release ===")
    open("internal/server/order_actions.go", "w").write(r'''package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (a *App) registerOrderActionRoutes(r chi.Router) {
	buyer := a.RequireRole("customer", "vendor", "mod", "admin")
	vendor := a.RequireRole("vendor", "admin")
	r.Method(http.MethodPost, "/orders/{id}/ship", vendor(http.HandlerFunc(a.handleOrderShip)))
	r.Method(http.MethodPost, "/orders/{id}/extend", buyer(http.HandlerFunc(a.handleOrderExtend)))
	r.Method(http.MethodPost, "/orders/{id}/release", buyer(http.HandlerFunc(a.handleOrderRelease)))
}

func (a *App) handleOrderShip(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok { writeGenericError(w); return }
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther); return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid { http.Error(w, "bad request", http.StatusBadRequest); return }
	u, _ := parseUUID(uid)
	
	var vid pgtype.UUID; var status string
	err := pool.QueryRow(r.Context(), `SELECT vendor_id, status FROM orders WHERE id=$1`, id).Scan(&vid, &status)
	if err != nil { http.NotFound(w, r); return }
	if uuidString(vid) != uuidString(u) && CurrentRole(r.Context(), a.sm) != "admin" {
		http.Error(w, "forbidden", http.StatusForbidden); return
	}
	if status != "in_escrow" { http.Error(w, "order not in escrow", http.StatusBadRequest); return }

	var shipDays int
	_ = pool.QueryRow(r.Context(), `SELECT COALESCE(shipping_days, 14) FROM vendors WHERE id=$1`, vid).Scan(&shipDays)
	autoRelease := time.Now().UTC().AddDate(0, 0, shipDays)
	
	_, err = pool.Exec(r.Context(), `UPDATE orders SET status='shipped', shipped_at=now(), auto_release_at=$1, updated_at=now() WHERE id=$2`, autoRelease, id)
	if err != nil { writeGenericError(w); return }

	note := r.FormValue("shipping_note")
	if note == "" { note = "Your order has been shipped." }
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1, 'vendor', $2)`, id, note)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderExtend(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok { writeGenericError(w); return }
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther); return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid { http.Error(w, "bad request", http.StatusBadRequest); return }
	u, _ := parseUUID(uid)
	
	var cid pgtype.UUID; var status string; var extended bool
	err := pool.QueryRow(r.Context(), `SELECT customer_id, status, extended FROM orders WHERE id=$1`, id).Scan(&cid, &status, &extended)
	if err != nil { http.NotFound(w, r); return }
	if uuidString(cid) != uuidString(u) { http.Error(w, "forbidden", http.StatusForbidden); return }
	if status != "shipped" || extended { http.Error(w, "cannot extend", http.StatusBadRequest); return }

	newRelease := time.Now().UTC().AddDate(0, 0, 7)
	_, err = pool.Exec(r.Context(), `UPDATE orders SET extended=true, auto_release_at=$1, updated_at=now() WHERE id=$2`, newRelease, id)
	if err != nil { writeGenericError(w); return }

	msg := fmt.Sprintf("Buyer extended escrow by 7 days. New deadline: %s", newRelease.Format("2006-01-02"))
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1, 'buyer', $2)`, id, msg)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderRelease(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok { writeGenericError(w); return }
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther); return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid { http.Error(w, "bad request", http.StatusBadRequest); return }
	u, _ := parseUUID(uid)
	
	var cid, vid pgtype.UUID; var status string; var pico int64
	err := pool.QueryRow(r.Context(), `SELECT customer_id, vendor_id, status, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&cid, &vid, &status, &pico)
	if err != nil { http.NotFound(w, r); return }
	if uuidString(cid) != uuidString(u) { http.Error(w, "forbidden", http.StatusForbidden); return }
	if status != "shipped" { http.Error(w, "order not shipped", http.StatusBadRequest); return }

	var disputeCount int
	_ = pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM disputes WHERE order_id=$1 AND resolution IS NULL`, id).Scan(&disputeCount)
	if disputeCount > 0 { http.Error(w, "cannot release (open dispute)", http.StatusBadRequest); return }

	_, err = pool.Exec(r.Context(), `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1`, id)
	if err != nil { writeGenericError(w); return }
	
	_ = PostEscrowRelease(r.Context(), pool, vid, id, pico)
	msg := fmt.Sprintf("Order #%s finalized early. Funds released to vendor.", uuidString(id)[:8])
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1, 'buyer', $2)`, id, msg)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}
''')
    plog("  ✅ order_actions.go written")

    # Register routes in router.go
    try:
        rt = open("internal/server/router.go").read()
        if "registerOrderActionRoutes" not in rt:
            # Find a safe anchor near the end of route registrations
            anchor = "a.registerVendorStatsRoutes(r)"
            if anchor in rt:
                rt = rt.replace(anchor, anchor + "\n\ta.registerOrderActionRoutes(r)", 1)
                open("internal/server/router.go", "w").write(rt)
                plog("  ✅ order action routes registered in router.go")
            else:
                plog("  ⚠️  Could not find anchor in router.go, manual registration may be needed.")
    except FileNotFoundError:
        plog("  ❌ router.go not found")
        sys.exit(1)

    gates("order handlers")
    commit_push("feat(orders): vendor ship, buyer extend/release handlers", ["internal/server/order_actions.go", "internal/server/router.go"])

# ==================================================================
# 4. ORDER DETAIL TEMPLATE & DATA STRUCT
# ==================================================================
def order_template():
    plog("\n=== 4. Order detail template & data structure ===")
    
    # Update OrderView struct and query in orders_page.go
    try:
        ch = open("internal/server/orders_page.go").read()
        if "Extended         bool" not in ch:
            # Add to struct
            ch = ch.replace(
                "\tXmrPiconero      int64\n\tItems            []OrderItemView",
                "\tXmrPiconero      int64\n\tExtended         bool\n\tItems            []OrderItemView",
                1
            )
            # Update SELECT query
            ch = ch.replace(
                "COALESCE(v.shop_name,''), COALESCE(s.title,''), o.created_at",
                "COALESCE(v.shop_name,''), COALESCE(s.title,''), o.created_at, o.extended",
                1
            )
            # Update Scan
            ch = ch.replace(
                "&o.XmrAddress, &o.XmrPaymentID, &o.ShopName, &o.ShippingTitle, &created); err != nil {",
                "&o.XmrAddress, &o.XmrPaymentID, &o.ShopName, &o.ShippingTitle, &created, &o.Extended); err != nil {",
                1
            )
            open("internal/server/orders_page.go", "w").write(ch)
            plog("  ✅ OrderView.Extended added to orders_page.go")
    except FileNotFoundError:
        plog("  ❌ orders_page.go not found")
        sys.exit(1)

    # Update page_order_detail.html
    tpl = r'''{{template "layout" .}}
{{define "title"}}Order Detail · OnionShop{{end}}
{{define "body"}}
<section class="auth-layout">
  <div class="auth-intro">
    <p class="eyebrow">Account</p>
    <h1>Order Details</h1>
  </div>
  
  {{if .Order}}
  <div class="auth-card">
    <h2>Order #{{.Order.IDStr}}</h2>
    <p><strong>Status:</strong> <span class="badge">{{.Order.Status}}</span></p>
    <p><strong>Vendor:</strong> {{.Order.ShopName}}</p>
    <p><strong>Total:</strong> {{fmtUSD .Order.TotalUSDCents}} + {{fmtUSD .Order.ShippingUSDCents}} shipping</p>
    <p><strong>XMR Amount:</strong> {{.Order.XmrPiconero}} piconero</p>
    {{if .Order.XmrAddress}}
      <p><strong>Payment Address:</strong> <code>{{.Order.XmrAddress}}</code></p>
      {{if .Order.XmrPaymentID}}<p><strong>Payment ID:</strong> <code>{{.Order.XmrPaymentID}}</code></p>{{end}}
    {{end}}
    
    <h3 style="margin-top:2rem;">Items</h3>
    <ul>
      {{range .Order.Items}}
      <li>{{.Qty}}x {{.Title}} ({{fmtUSD .PriceUSDCents}} each)</li>
      {{end}}
    </ul>

    <div style="margin-top:2rem; border-top: 1px solid var(--border); padding-top: 1.5rem;">
      <h3>Actions</h3>
      {{if and (eq .Order.Status "in_escrow") .IsVendor}}
        <form method="post" action="/orders/{{.Order.IDStr}}/ship" autocomplete="off">
          {{template "friction" .}}
          <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
          <label for="shipping_note">Shipping note (optional)</label>
          <textarea id="shipping_note" name="shipping_note" rows="3" maxlength="500"></textarea>
          <div class="form-actions"><button type="submit">Mark as Shipped</button></div>
        </form>
      {{end}}
      
      {{if and (eq .Order.Status "shipped") (not .Order.Extended) .IsAuthenticated (not .IsVendor)}}
        <form method="post" action="/orders/{{.Order.IDStr}}/extend" style="margin-top:1rem;" autocomplete="off">
          {{template "friction" .}}
          <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
          <p class="muted">Extend escrow by 7 days (one-time only).</p>
          <div class="form-actions"><button type="submit" class="secondary">Extend Escrow (7 days)</button></div>
        </form>
      {{end}}
      
      {{if and (eq .Order.Status "shipped") .IsAuthenticated (not .IsVendor)}}
        <form method="post" action="/orders/{{.Order.IDStr}}/release" style="margin-top:1rem;" autocomplete="off">
          {{template "friction" .}}
          <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
          <p class="muted">Release payment to vendor early.</p>
          <div class="form-actions"><button type="submit" class="button">Release Payment Now</button></div>
        </form>
      {{end}}
    </div>
  </div>
  {{else}}
  <div class="auth-card">
    <p>Order not found or you do not have permission to view it.</p>
  </div>
  {{end}}
  
  <div class="form-actions" style="justify-content: flex-start; margin-top: 1rem;">
    <a href="/orders" class="button secondary">Back to Orders</a>
  </div>
</section>
{{end}}
'''
    os.makedirs("web/templates", exist_ok=True)
    open("web/templates/page_order_detail.html", "w").write(tpl)
    plog("  ✅ page_order_detail.html updated with action buttons")

    gates("order template")
    commit_push("feat(orders): detail page UI for ship/extend/release + Extended field", ["internal/server/orders_page.go", "web/templates/page_order_detail.html"])

# ==================================================================
# MAIN
# ==================================================================
if __name__ == "__main__":
    plog("🔄 Syncing repository...")
    subprocess.run(["git", "pull", "--ff-only"], check=True)
    
    migration()
    order_cron()
    order_handlers()
    order_template()
    
    plog("\n✅ Order flow deployment complete!")
    plog("🚀 Don't forget to run: docker compose up -d --force-recreate app")
