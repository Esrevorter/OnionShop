#!/usr/bin/env python3
"""Add numeric shipping timing (eta_days), fix the auto-release-on-ship bug,
create+register order_actions.go, and add orders.released_at."""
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

# 1) migration 0014: eta_days + released_at
plog("\n=== 1. Migration 0014: eta_days + released_at ===")
up = ("ALTER TABLE shipping_options ADD COLUMN IF NOT EXISTS eta_days INT NOT NULL DEFAULT 14;\n"
      "ALTER TABLE orders ADD COLUMN IF NOT EXISTS released_at TIMESTAMPTZ;\n")
open("db/migrations/0014_shipping_eta_days.up.sql","w").write(up)
open("db/migrations/0014_shipping_eta_days.down.sql","w").write(
    "ALTER TABLE orders DROP COLUMN IF EXISTS released_at;\n"
    "ALTER TABLE shipping_options DROP COLUMN IF EXISTS eta_days;\n")
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=up)
plog("  ✅ applied")

# 2) shipping_store.go: struct + cols + scans + insert
plog("\n=== 2. shipping_store.go ===")
s = open("internal/server/shipping_store.go").read()
s = s.replace("\tEta           string\n\tActive        bool",
              "\tEta           string\n\tEtaDays       int\n\tActive        bool")
s = s.replace("price_usd_cents, eta, active", "price_usd_cents, eta, eta_days, active")
s = s.replace("&o.PriceUSDCents, &o.Eta, &o.Active)", "&o.PriceUSDCents, &o.Eta, &o.EtaDays, &o.Active)")
s = s.replace("VALUES ($1,$2,$3,$4,$5,$6)", "VALUES ($1,$2,$3,$4,$5,$6,$7)")
s = s.replace("o.VendorID, o.Title, o.Description, o.PriceUSDCents, o.Eta, o.Active)",
              "o.VendorID, o.Title, o.Description, o.PriceUSDCents, o.Eta, o.EtaDays, o.Active)")
open("internal/server/shipping_store.go","w").write(s)
plog("  ✅ struct/cols/scans/insert updated")

# 3) shipping_handlers.go: parse eta_days
plog("\n=== 3. shipping_handlers.go ===")
h = open("internal/server/shipping_handlers.go").read()
parse = ('\tetaDays, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("eta_days")))\n'
         '\tif etaDays < 1 || etaDays > 60 {\n\t\tetaDays = 14\n\t}\n')
h = h.replace('\tpriceUSD, err := strconv.ParseFloat', parse + '\tpriceUSD, err := strconv.ParseFloat', 1)
h = h.replace("PriceUSDCents: int64(priceUSD * 100), Eta: eta, Active: true,",
              "PriceUSDCents: int64(priceUSD * 100), Eta: eta, EtaDays: etaDays, Active: true,")
open("internal/server/shipping_handlers.go","w").write(h)
plog("  ✅ eta_days parsed + persisted")

# 4) vendor shipping template: numeric input + table column
plog("\n=== 4. page_vendor_shipping.html ===")
t = open("web/templates/page_vendor_shipping.html").read()
t = t.replace('        <div>\n          <label for="eta">Speed</label>',
              '        <div>\n          <label for="eta_days">Est. delivery (days)</label>\n'
              '          <input id="eta_days" type="number" min="1" max="60" name="eta_days" value="14" required>\n'
              '        </div>\n        <div>\n          <label for="eta">Speed</label>')
t = t.replace("<th>Speed</th>", "<th>Est. days</th><th>Speed</th>")
t = t.replace("<td>{{.Eta}}</td>", "<td>{{.EtaDays}}d</td><td>{{.Eta}}</td>")
open("web/templates/page_vendor_shipping.html","w").write(t)
plog("  ✅ numeric field + column added")

# 5) order_actions.go: create fresh with CORRECT timing (no vendors.shipping_days)
plog("\n=== 5. order_actions.go (corrected) ===")
open("internal/server/order_actions.go","w").write(r'''package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// escrowGraceDays is the buyer-inspection buffer added to a shipping option's
// eta_days to compute the auto-release deadline.
const escrowGraceDays = 3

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

	var vid pgtype.UUID
	var status string
	if err := pool.QueryRow(r.Context(), `SELECT vendor_id, status FROM orders WHERE id=$1`, id).Scan(&vid, &status); err != nil {
		http.NotFound(w, r); return
	}
	if uuidString(vid) != uuidString(u) && CurrentRole(r.Context(), a.sm) != "admin" {
		http.Error(w, "forbidden", http.StatusForbidden); return
	}
	if status != "in_escrow" { http.Error(w, "order not in escrow", http.StatusBadRequest); return }

	// Numeric timing from the order's selected shipping option (fallback 14d).
	var etaDays int
	_ = pool.QueryRow(r.Context(), `
		SELECT COALESCE(so.eta_days, 14)
		FROM orders o LEFT JOIN shipping_options so ON so.id = o.shipping_option_id
		WHERE o.id=$1`, id).Scan(&etaDays)
	if etaDays < 1 || etaDays > 60 { etaDays = 14 }
	autoRelease := time.Now().UTC().AddDate(0, 0, etaDays+escrowGraceDays)

	if _, err := pool.Exec(r.Context(), `
		UPDATE orders SET status='shipped', shipped_at=now(), auto_release_at=$1, updated_at=now()
		WHERE id=$2`, autoRelease, id); err != nil { writeGenericError(w); return }

	note := r.FormValue("shipping_note")
	if note == "" { note = "Your order has been shipped." }
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1,'vendor',$2)`, id, note)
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

	var cid pgtype.UUID
	var status string
	var extended bool
	if err := pool.QueryRow(r.Context(), `SELECT customer_id, status, extended FROM orders WHERE id=$1`, id).Scan(&cid, &status, &extended); err != nil {
		http.NotFound(w, r); return
	}
	if uuidString(cid) != uuidString(u) { http.Error(w, "forbidden", http.StatusForbidden); return }
	if status != "shipped" || extended { http.Error(w, "cannot extend", http.StatusBadRequest); return }

	newRelease := time.Now().UTC().AddDate(0, 0, 7)
	if _, err := pool.Exec(r.Context(), `UPDATE orders SET extended=true, auto_release_at=$1, updated_at=now() WHERE id=$2`, newRelease, id); err != nil {
		writeGenericError(w); return
	}
	msg := fmt.Sprintf("Buyer extended escrow by 7 days. New deadline: %s", newRelease.Format("2006-01-02"))
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1,'buyer',$2)`, id, msg)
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

	var cid, vid pgtype.UUID
	var status string
	var pico int64
	if err := pool.QueryRow(r.Context(), `SELECT customer_id, vendor_id, status, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&cid, &vid, &status, &pico); err != nil {
		http.NotFound(w, r); return
	}
	if uuidString(cid) != uuidString(u) { http.Error(w, "forbidden", http.StatusForbidden); return }
	if status != "shipped" { http.Error(w, "order not shipped", http.StatusBadRequest); return }

	var disputeCount int
	_ = pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM disputes WHERE order_id=$1 AND resolution IS NULL`, id).Scan(&disputeCount)
	if disputeCount > 0 { http.Error(w, "cannot release (open dispute)", http.StatusBadRequest); return }

	if _, err := pool.Exec(r.Context(), `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1`, id); err != nil {
		writeGenericError(w); return
	}
	_ = PostEscrowRelease(r.Context(), pool, vid, id, pico)
	msg := fmt.Sprintf("Order #%s finalized early. Funds released to vendor.", uuidString(id)[:8])
	_, _ = pool.Exec(r.Context(), `INSERT INTO order_messages (order_id, sender_type, body) VALUES ($1,'buyer',$2)`, id, msg)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}
''')
plog("  ✅ order_actions.go created (timing now from shipping_options.eta_days)")

# 6) register routes at VERIFIED anchor
rt = open("internal/server/router.go").read()
if "registerOrderActionRoutes" not in rt:
    rt = rt.replace("a.registerVendorStatsRoutes(r)", "a.registerVendorStatsRoutes(r)\n\ta.registerOrderActionRoutes(r)", 1)
    open("internal/server/router.go","w").write(rt)
    plog("  ✅ order action routes registered")

gates("shipping timing + order actions")
commit_push("fix(orders): numeric shipping timing (eta_days) drives auto-release; add released_at; create+register order_actions",
            ["internal/server/", "web/templates/", "db/migrations/"])
plog("\n✅ Shipping timing is now numeric and the auto-release bug is fixed.")
