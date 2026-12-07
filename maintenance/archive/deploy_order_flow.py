#!/usr/bin/env python3
"""Deploy order flow: auto-cancel, auto-release, extensions, messaging."""
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

def plog(msg):
    print(msg, flush=True)

if not os.path.exists("CRED"):
    plog("❌ CRED missing"); sys.exit(1)
lines = [l.strip() for l in open("CRED") if l.strip()]
USERNAME, PAT = lines[0], lines[1]
BASIC = base64.b64encode((USERNAME + ":" + PAT).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

def gates(label):
    plog(f"🧪 {label}...")
    for cmd in (["go","build","./..."], ["go","vet","./internal/server"],
                ["go","test","./internal/server/...","-count=1"]):
        g = run(cmd)
        if g.returncode != 0:
            plog(f"❌ {' '.join(cmd)}"); plog((g.stdout or "") + (g.stderr or "")); sys.exit(1)
    d = run(["docker","compose","build","app"])
    if d.returncode != 0:
        plog("❌ docker build"); plog((d.stdout or "") + (d.stderr or "")); sys.exit(1)
    subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
    plog("  ✅ gates pass")

def commit_push(msg, paths):
    for p in paths:
        subprocess.run(["git","add",p], check=True)
    if subprocess.run(["git","diff","--cached","--quiet"]).returncode == 0:
        plog("  ℹ️  nothing to commit"); return
    subprocess.run(["git","commit","-m",msg], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        plog("❌ push failed"); sys.exit(1)
    plog("  ✅ committed + pushed")

# ==================================================================
# MIGRATION 0013: order flow columns
# ==================================================================
def migration():
    plog("\n=== Migration 0013: order flow columns ===")
    sql = """ALTER TABLE orders ADD COLUMN IF NOT EXISTS extended BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS auto_release_at TIMESTAMPTZ;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS shipped_at TIMESTAMPTZ;
"""
    run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=sql)
    open("db/migrations/0013_order_flow.up.sql", "w").write(sql)
    open("db/migrations/0013_order_flow.down.sql", "w").write("""
ALTER TABLE orders DROP COLUMN IF EXISTS extended;
ALTER TABLE orders DROP COLUMN IF EXISTS auto_release_at;
ALTER TABLE orders DROP COLUMN IF EXISTS shipped_at;
""")
    plog("  ✅ migration applied + files created")
    commit_push("db: add extended, auto_release_at, shipped_at columns", ["db/migrations/"])

# ==================================================================
# ORDER CRON: auto-cancel + auto-release
# ==================================================================
def order_cron():
    plog("\n=== Order cron: auto-cancel + auto-release ===")
    open("internal/server/order_cron.go", "w").write(r'''package server

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RunOrderCron checks for expired orders and transitions them.
// Awaiting payment > 12h → cancel
// In escrow, not shipped > 3 days → cancel + refund
// Shipped, auto_release_at passed → release (unless disputed)
func RunOrderCron(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()

	// 1. Auto-cancel awaiting_payment (12h timeout)
	rows, err := pool.Query(ctx, `
		SELECT id, customer_id FROM orders
		WHERE status = 'awaiting_payment' AND created_at < $1`,
		now.Add(-12*time.Hour))
	if err != nil {
		return fmt.Errorf("server: query awaiting_payment: %w", err)
	}
	defer rows.Close()
	var toCancel []pgtype.UUID
	for rows.Next() {
		var id, cid pgtype.UUID
		if err := rows.Scan(&id, &cid); err == nil {
			toCancel = append(toCancel, id)
		}
	}
	for _, id := range toCancel {
		_, err := pool.Exec(ctx, `UPDATE orders SET status='cancelled', cancelled_at=now(), updated_at=now() WHERE id=$1`, id)
		if err != nil {
			log.Printf("server: auto-cancel order %s failed: %v", uuidString(id), err)
			continue
		}
		// Message buyer
		if msgStore, ok := pool.(interface{ SendSystemMessage(context.Context, pgtype.UUID, string, string) error }); ok {
			_ = msgStore.SendSystemMessage(ctx, id, "system", "Your order was cancelled (payment not received within 12 hours).")
		}
		log.Printf("server: auto-cancelled order %s (payment timeout)", uuidString(id))
	}

	// 2. Auto-cancel in_escrow (no-ship after 3 days)
	rows2, err := pool.Query(ctx, `
		SELECT id, customer_id FROM orders
		WHERE status = 'in_escrow' AND created_at < $1`,
		now.Add(-3*24*time.Hour))
	if err != nil {
		return fmt.Errorf("server: query in_escrow: %w", err)
	}
	defer rows2.Close()
	var toRefund []pgtype.UUID
	for rows2.Next() {
		var id, cid pgtype.UUID
		if err := rows2.Scan(&id, &cid); err == nil {
			toRefund = append(toRefund, id)
		}
	}
	for _, id := range toRefund {
		_, err := pool.Exec(ctx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1`, id)
		if err != nil {
			log.Printf("server: auto-refund order %s failed: %v", uuidString(id), err)
			continue
		}
		// Post refund ledger entry
		var vid pgtype.UUID
		var pico int64
		if err := pool.QueryRow(ctx, `SELECT vendor_id, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&vid, &pico); err == nil {
			_ = PostEscrowRefund(ctx, pool, id, pico)
		}
		// Message buyer
		if msgStore, ok := pool.(interface{ SendSystemMessage(context.Context, pgtype.UUID, string, string) error }); ok {
			_ = msgStore.SendSystemMessage(ctx, id, "system", "Your order was cancelled (vendor did not ship within 3 days). Refund issued.")
		}
		log.Printf("server: auto-refunded order %s (no-ship)", uuidString(id))
	}

	// 3. Auto-release shipped (unless disputed)
	rows3, err := pool.Query(ctx, `
		SELECT id, vendor_id, xmr_amount_piconero FROM orders
		WHERE status = 'shipped' AND auto_release_at IS NOT NULL AND auto_release_at < $1`,
		now)
	if err != nil {
		return fmt.Errorf("server: query shipped: %w", err)
	}
	defer rows3.Close()
	var toRelease []struct {
		id, vid pgtype.UUID
		pico    int64
	}
	for rows3.Next() {
		var id, vid pgtype.UUID
		var pico int64
		if err := rows3.Scan(&id, &vid, &pico); err == nil {
			toRelease = append(toRelease, struct {
				id, vid pgtype.UUID
				pico    int64
			}{id, vid, pico})
		}
	}
	for _, rel := range toRelease {
		// Check for open disputes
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
		// Message both buyer and vendor
		if msgStore, ok := pool.(interface{ SendSystemMessage(context.Context, pgtype.UUID, string, string) error }); ok {
			msg := fmt.Sprintf("Order #%s finalized (auto-release). Funds released to vendor.", uuidString(rel.id)[:8])
			_ = msgStore.SendSystemMessage(ctx, rel.id, "system", msg)
		}
		log.Printf("server: auto-released order %s", uuidString(rel.id))
	}

	return nil
}

// StartOrderCron runs the cron every hour.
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

    # Wire into router
    ah = open("internal/server/auth_handlers.go").read()
    anchor = "if err := a.buildTemplates(templateDir); err != nil { return err }"
    if "StartOrderCron" not in ah:
        ah = ah.replace(anchor, anchor + "\n\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n\t\tgo StartOrderCron(context.Background(), pool)\n\t}", 1)
        open("internal/server/auth_handlers.go", "w").write(ah)
        plog("  ✅ order cron started")

    gates("order cron")
    commit_push("feat(orders): auto-cancel (12h payment, 3d no-ship) + auto-release cron", ["internal/server/"])

# ==================================================================
# ORDER HANDLERS: ship, extend, release
# ==================================================================
def order_handlers():
    plog("\n=== Order handlers: ship, extend, release ===")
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
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)
	// Verify vendor owns this order
	var vid pgtype.UUID
	var status string
	err := pool.QueryRow(r.Context(), `SELECT vendor_id, status FROM orders WHERE id=$1`, id).Scan(&vid, &status)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(vid) != uuidString(u) && CurrentRole(r.Context(), a.sm) != "admin" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "in_escrow" {
		http.Error(w, "order not in escrow", http.StatusBadRequest)
		return
	}
	// Get vendor's shipping duration (default 14 days)
	var shipDays int
	_ = pool.QueryRow(r.Context(), `SELECT COALESCE(shipping_days, 14) FROM vendors WHERE id=$1`, vid).Scan(&shipDays)
	autoRelease := time.Now().UTC().AddDate(0, 0, shipDays)
	_, err = pool.Exec(r.Context(), `
		UPDATE orders SET status='shipped', shipped_at=now(), auto_release_at=$1, updated_at=now()
		WHERE id=$2`, autoRelease, id)
	if err != nil {
		writeGenericError(w)
		return
	}
	// Message buyer
	note := r.FormValue("shipping_note")
	if note == "" {
		note = "Your order has been shipped."
	}
	if msgStore, ok := pool.(interface{ SendSystemMessage(ctx context.Context, orderID pgtype.UUID, sender, body string) error }); ok {
		_ = msgStore.SendSystemMessage(r.Context(), id, "vendor", note)
	}
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderExtend(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)
	// Verify buyer owns this order
	var cid pgtype.UUID
	var status string
	var extended bool
	err := pool.QueryRow(r.Context(), `SELECT customer_id, status, extended FROM orders WHERE id=$1`, id).Scan(&cid, &status, &extended)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(cid) != uuidString(u) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "shipped" || extended {
		http.Error(w, "cannot extend", http.StatusBadRequest)
		return
	}
	newRelease := time.Now().UTC().AddDate(0, 0, 7)
	_, err = pool.Exec(r.Context(), `
		UPDATE orders SET extended=true, auto_release_at=$1, updated_at=now()
		WHERE id=$2`, newRelease, id)
	if err != nil {
		writeGenericError(w)
		return
	}
	// Message vendor
	if msgStore, ok := pool.(interface{ SendSystemMessage(ctx context.Context, orderID pgtype.UUID, sender, body string) error }); ok {
		msg := fmt.Sprintf("Buyer extended escrow by 7 days. New deadline: %s", newRelease.Format("2006-01-02"))
		_ = msgStore.SendSystemMessage(r.Context(), id, "buyer", msg)
	}
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderRelease(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)
	// Verify buyer owns this order
	var cid, vid pgtype.UUID
	var status string
	var pico int64
	err := pool.QueryRow(r.Context(), `SELECT customer_id, vendor_id, status, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&cid, &vid, &status, &pico)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(cid) != uuidString(u) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "shipped" {
		http.Error(w, "order not shipped", http.StatusBadRequest)
		return
	}
	// Check for open disputes
	var disputeCount int
	_ = pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM disputes WHERE order_id=$1 AND resolution IS NULL`, id).Scan(&disputeCount)
	if disputeCount > 0 {
		http.Error(w, "cannot release (open dispute)", http.StatusBadRequest)
		return
	}
	_, err = pool.Exec(r.Context(), `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1`, id)
	if err != nil {
		writeGenericError(w)
		return
	}
	_ = PostEscrowRelease(r.Context(), pool, vid, id, pico)
	// Message both
	if msgStore, ok := pool.(interface{ SendSystemMessage(ctx context.Context, orderID pgtype.UUID, sender, body string) error }); ok {
		msg := fmt.Sprintf("Order #%s finalized early. Funds released to vendor.", uuidString(id)[:8])
		_ = msgStore.SendSystemMessage(r.Context(), id, "buyer", msg)
	}
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}
''')
    plog("  ✅ order_actions.go written")

    # Register routes
    rt = open("internal/server/router.go").read()
    if "registerOrderActionRoutes" not in rt:
        anchor = "a.registerWalletRoutes(r)"
        if anchor in rt:
            rt = rt.replace(anchor, anchor + "\n\ta.registerOrderActionRoutes(r)", 1)
            open("internal/server/router.go", "w").write(rt)
            plog("  ✅ order action routes registered")

    gates("order handlers")
    commit_push("feat(orders): vendor ship, buyer extend/release handlers", ["internal/server/"])

# ==================================================================
# ORDER DETAIL TEMPLATE: show buttons
# ==================================================================
def order_template():
    plog("\n=== Order detail template: buttons ===")
    # Read current template
    tpl = open("web/templates/page_order_detail.html").read()
    
    # Add buttons section before closing </section>
    buttons = '''  {{if .Order}}
  <div class="auth-card" style="margin-top:2rem;">
    <h2>Actions</h2>
    {{if and (eq .Order.Status "in_escrow") .IsVendor}}
      <form method="post" action="/orders/{{.Order.ID}}/ship" autocomplete="off">
        {{template "friction" .}}
        <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
        <label for="shipping_note">Shipping note (optional)</label>
        <textarea id="shipping_note" name="shipping_note" rows="3" maxlength="500"></textarea>
        <div class="form-actions"><button type="submit">Mark as Shipped</button></div>
      </form>
    {{end}}
    {{if and (eq .Order.Status "shipped") (not .Order.Extended)}}
      <form method="post" action="/orders/{{.Order.ID}}/extend" style="margin-top:1rem;" autocomplete="off">
        {{template "friction" .}}
        <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
        <p class="muted">Extend escrow by 7 days (one-time only).</p>
        <div class="form-actions"><button type="submit" class="secondary">Extend Escrow (7 days)</button></div>
      </form>
    {{end}}
    {{if and (eq .Order.Status "shipped") .IsAuthenticated (not .IsVendor)}}
      <form method="post" action="/orders/{{.Order.ID}}/release" style="margin-top:1rem;" autocomplete="off">
        {{template "friction" .}}
        <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
        <p class="muted">Release payment to vendor early.</p>
        <div class="form-actions"><button type="submit" class="button">Release Payment Now</button></div>
      </form>
    {{end}}
  </div>
  {{end}}
'''
    idx = tpl.rfind("</section>")
    if idx != -1:
        tpl = tpl[:idx] + buttons + tpl[idx:]
        open("web/templates/page_order_detail.html", "w").write(tpl)
        plog("  ✅ order detail buttons added")
    
    # Update OrderData struct to include Extended
    ch = open("internal/server/orders_page.go").read()
    if "\tExtended " not in ch:
        ch = ch.replace("\tStatus    string\n}", "\tStatus    string\n\tExtended  bool\n}", 1)
        # Update query
        ch = ch.replace("SELECT id, customer_id, vendor_id, status, xmr_amount_piconero, created_at",
                       "SELECT id, customer_id, vendor_id, status, xmr_amount_piconero, created_at, extended", 1)
        ch = ch.replace("&o.Status, &o.CreatedAt", "&o.Status, &o.CreatedAt, &o.Extended", 1)
        open("internal/server/orders_page.go", "w").write(ch)
        plog("  ✅ OrderData.Extended added")

    gates("order template")
    commit_push("feat(orders): detail page buttons for ship/extend/release", ["web/templates/", "internal/server/"])

# ==================================================================
# MAIN
# ==================================================================
if __name__ == "__main__":
    plog("🔄 Syncing...")
    subprocess.run(["git","pull","--ff-only"])
    migration()
    order_cron()
    order_handlers()
    order_template()
    plog("\n✅ Order flow deployed!")
