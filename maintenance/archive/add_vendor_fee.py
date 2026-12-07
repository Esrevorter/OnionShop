#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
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
# 1. MIGRATION 0015: site_settings + vendor_fee_payments
# ==================================================================
plog("\n=== 1. Migration 0015 ===")
up = """CREATE TABLE IF NOT EXISTS site_settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO site_settings(key, value) VALUES ('vendor_fee_usd_cents','0')
    ON CONFLICT (key) DO NOTHING;

CREATE TABLE IF NOT EXISTS vendor_fee_payments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    vendor_id       UUID NOT NULL REFERENCES vendors(id) ON DELETE CASCADE,
    amount_piconero BIGINT NOT NULL CHECK (amount_piconero > 0),
    xmr_address     TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'awaiting_payment'
                    CHECK (status IN ('awaiting_payment','paid','expired')),
    tx_hash         TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    paid_at         TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS vendor_fee_active_idx
    ON vendor_fee_payments(vendor_id) WHERE status = 'awaiting_payment';
CREATE UNIQUE INDEX IF NOT EXISTS vendor_fee_paid_idx
    ON vendor_fee_payments(vendor_id) WHERE status = 'paid';
"""
open("db/migrations/0015_vendor_fee.up.sql","w").write(up)
open("db/migrations/0015_vendor_fee.down.sql","w").write(
    "DROP TABLE IF EXISTS vendor_fee_payments;\nDROP TABLE IF EXISTS site_settings;\n")
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=up)
plog("  ✅ migration applied")

# ==================================================================
# 2. vendor_fee.go: store + handlers + fee poller
# ==================================================================
plog("\n=== 2. vendor_fee.go ===")
open("internal/server/vendor_fee.go","w").write(r'''package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ---- store ----

func vendorFeeCents(ctx context.Context, pool *pgxpool.Pool) int64 {
	var v string
	_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='vendor_fee_usd_cents'`).Scan(&v)
	n, _ := strconv.ParseInt(v, 10, 64)
	if n < 0 {
		return 0
	}
	return n
}

func vendorFeePaidInfo(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) (bool, string) {
	var tx string
	err := pool.QueryRow(ctx, `SELECT COALESCE(tx_hash,'') FROM vendor_fee_payments
	                           WHERE vendor_id=$1 AND status='paid'`, vendorID).Scan(&tx)
	return err == nil, tx
}

type FeeView struct {
	AmountPico int64
	Address    string
	Status     string
	CreatedAt  string
}

func vendorFeeActive(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) *FeeView {
	var f FeeView
	var id pgtype.UUID
	var created interface{}
	err := pool.QueryRow(ctx, `SELECT id, amount_piconero, xmr_address, status, created_at
	                           FROM vendor_fee_payments
	                           WHERE vendor_id=$1 AND status='awaiting_payment'`, vendorID).
		Scan(&id, &f.AmountPico, &f.Address, &f.Status, &created)
	if err != nil {
		return nil
	}
	cs := fmt.Sprintf("%v", created)
	if len(cs) > 16 {
		cs = cs[:16]
	}
	f.CreatedAt = cs
	return &f
}

// vendorFeeSettled is the hard gate: fee disabled (0) or paid.
func vendorFeeSettled(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) bool {
	if vendorFeeCents(ctx, pool) <= 0 {
		return true
	}
	paid, _ := vendorFeePaidInfo(ctx, pool, vendorID)
	return paid
}

// ---- routes ----

func (a *App) registerVendorFeeRoutes(r chi.Router) {
	vendorOrAdmin := a.RequireRole("vendor", "admin")
	adminOnly := a.RequireRole("admin")
	r.Method(http.MethodGet, "/vendor/fee", vendorOrAdmin(http.HandlerFunc(a.handleVendorFeeGet)))
	r.Method(http.MethodPost, "/vendor/fee", vendorOrAdmin(http.HandlerFunc(a.handleVendorFeePost)))
	r.Method(http.MethodGet, "/admin/settings", adminOnly(http.HandlerFunc(a.handleAdminSettings)))
	r.Method(http.MethodPost, "/admin/settings", adminOnly(http.HandlerFunc(a.handleAdminSettingsPost)))
}

// ---- vendor side ----

type VendorFeeData struct {
	AuthData
	FeeCents int64
	FeeZero  bool
	Paid     bool
	TxHash   string
	Active   *FeeView
}

func (a *App) handleVendorFeeGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	var vid pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM vendors WHERE user_id=$1`, uid).Scan(&vid); err != nil {
		http.Redirect(w, r, "/vendor/apply", http.StatusSeeOther)
		return
	}
	data := VendorFeeData{AuthData: a.baseData(r)}
	data.FeeCents = vendorFeeCents(ctx, pool)
	if data.FeeCents <= 0 {
		data.FeeZero = true
	} else if paid, tx := vendorFeePaidInfo(ctx, pool, vid); paid {
		data.Paid, data.TxHash = true, tx
	} else {
		data.Active = vendorFeeActive(ctx, pool, vid)
	}
	a.renderAs(w, "vendor_fee", http.StatusOK, data)
}

func (a *App) handleVendorFeePost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	var vid pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM vendors WHERE user_id=$1`, uid).Scan(&vid); err != nil {
		http.Redirect(w, r, "/vendor/apply", http.StatusSeeOther)
		return
	}
	cents := vendorFeeCents(ctx, pool)
	if cents <= 0 {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	if paid, _ := vendorFeePaidInfo(ctx, pool, vid); paid {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	if vendorFeeActive(ctx, pool, vid) != nil {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	oracle := ratesOracle
	if oracle == nil {
		oracle = NewExchangeRates()
	}
	pico := oracle.USDCentsToPiconero(cents)
	var payID pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&payID); err != nil {
		writeGenericError(w)
		return
	}
	addr, _, err := NewMoneroProvider().CreatePaymentAddress(ctx, payID)
	if err != nil || addr == "" {
		log.Printf("server: vendor fee address creation failed: %v", sanitizedErr(err))
		writeGenericError(w)
		return
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO vendor_fee_payments (vendor_id, amount_piconero, xmr_address)
		VALUES ($1,$2,$3)`, vid, pico, addr); err != nil {
		log.Printf("server: vendor fee row insert failed: %v", sanitizedErr(err))
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
}

// ---- admin side ----

type ApplicantView struct {
	Username string
	ShopName string
	Approved bool
	FeeState string
}

type AdminSettingsData struct {
	AuthData
	FeeUSD     string
	Applicants []ApplicantView
	Flash      string
}

func (a *App) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	cents := vendorFeeCents(ctx, pool)
	data := AdminSettingsData{
		AuthData: a.baseData(r),
		FeeUSD:   strconv.FormatFloat(float64(cents)/100, 'f', 2, 64),
	}
	if r.URL.Query().Get("saved") == "1" {
		data.Flash = "Vendor fee updated."
	}
	rows, err := pool.Query(ctx, `
		SELECT u.username, COALESCE(v.shop_name,''), v.approved,
		       COALESCE((SELECT p.status FROM vendor_fee_payments p
		                 WHERE p.vendor_id=v.id ORDER BY p.created_at DESC LIMIT 1),'none')
		FROM vendors v JOIN users u ON u.id=v.user_id
		ORDER BY v.created_at DESC`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var av ApplicantView
			if err := rows.Scan(&av.Username, &av.ShopName, &av.Approved, &av.FeeState); err == nil {
				data.Applicants = append(data.Applicants, av)
			}
		}
	}
	a.renderAs(w, "admin_settings", http.StatusOK, data)
}

func (a *App) handleAdminSettingsPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("fee_usd")), 64)
	if err != nil || f < 0 || f > 100000 {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}
	cents := int64(f * 100)
	if _, err := pool.Exec(ctx, `
		INSERT INTO site_settings(key, value, updated_at) VALUES ('vendor_fee_usd_cents',$1,now())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`,
		strconv.FormatInt(cents, 10)); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/settings?saved=1", http.StatusSeeOther)
}

// ---- fee poller ----

func StartVendorFeePoller(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pollVendorFees(ctx, pool, provider)
		}
	}
}

func pollVendorFees(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) {
	_, _ = pool.Exec(ctx, `UPDATE vendor_fee_payments SET status='expired'
	                       WHERE status='awaiting_payment' AND created_at < now() - interval '12 hours'`)
	rows, err := pool.Query(ctx, `SELECT id, amount_piconero FROM vendor_fee_payments
	                              WHERE status='awaiting_payment' AND created_at > now() - interval '12 hours'`)
	if err != nil {
		log.Printf("server: vendor fee query failed: %v", sanitizedErr(err))
		return
	}
	defer rows.Close()
	var pending []struct {
		id   pgtype.UUID
		pico int64
	}
	for rows.Next() {
		var p struct {
			id   pgtype.UUID
			pico int64
		}
		if err := rows.Scan(&p.id, &p.pico); err == nil {
			pending = append(pending, p)
		}
	}
	for _, p := range pending {
		paid, tx, err := provider.CheckPayment(ctx, p.id, p.pico)
		if err != nil || !paid {
			continue
		}
		if _, err := pool.Exec(ctx, `UPDATE vendor_fee_payments
		                             SET status='paid', tx_hash=$1, paid_at=now()
		                             WHERE id=$2 AND status='awaiting_payment'`, tx, p.id); err != nil {
			log.Printf("server: vendor fee mark-paid failed: %v", sanitizedErr(err))
			continue
		}
		log.Printf("server: vendor fee paid for payment %s (tx %s)", uuidString(p.id), tx)
	}
}
''')
plog("  ✅ vendor_fee.go written")

# ==================================================================
# 3. Templates
# ==================================================================
plog("\n=== 3. Templates ===")
open("web/templates/page_vendor_fee.html","w").write('''{{template "layout" .}}
{{define "title"}}Vendor Fee · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Vendor Registration Fee</h1>
    <a href="/vendor/products" class="btn-secondary">← My Listings</a>
  </div>

  {{if .FeeZero}}
    <div class="notice"><strong>No fee required.</strong> The admin has set the vendor fee to zero; your application proceeds directly to admin approval.</div>
  {{else if .Paid}}
    <div class="notice"><strong>Fee paid.</strong> Transaction: <code>{{.TxHash}}</code>. Your shop is awaiting admin approval.</div>
  {{else if .Active}}
    <div class="auth-card" style="max-width:600px;">
      <h2>Send exactly {{fmtXMR .Active.AmountPico}} XMR</h2>
      <p class="lede" style="font-size:.9rem;">Detection is automatic once the transaction confirms. The registration fee is non-refundable.</p>
      <code style="word-break:break-all; display:block; margin:.75rem 0; padding:.6rem; background:var(--surface);">{{.Active.Address}}</code>
      <p class="muted">Status: {{.Active.Status}} · Requested: {{.Active.CreatedAt}}</p>
    </div>
  {{else}}
    <div class="auth-card" style="max-width:600px;">
      <h2>Fee required: {{fmtFiat .FeeCents $.PreferredCurrency}}</h2>
      <p class="lede" style="font-size:.9rem;">Payable in XMR at the current rate. A unique payment address will be generated. The fee is non-refundable and admin approval is still required afterwards.</p>
      <form method="post" action="/vendor/fee" autocomplete="off">
        <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
        <div class="form-actions"><button type="submit">Create Payment Request</button></div>
      </form>
    </div>
  {{end}}
</section>
{{end}}
''')

open("web/templates/page_admin_settings.html","w").write('''{{template "layout" .}}
{{define "title"}}Site Settings · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Site Settings</h1>
    <a href="/admin" class="btn-secondary">← Back to Dashboard</a>
  </div>

  <div class="auth-card" style="max-width:600px;">
    <h2>Vendor Registration Fee</h2>
    <p class="lede" style="font-size:.9rem;">One-time XMR fee (entered in USD) a vendor must pay before their shop can operate. Approval in the vendor queue is still required. Set 0 to disable.</p>
    <form method="post" action="/admin/settings" autocomplete="off">
      <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
      <label for="fee_usd">Fee (USD, 0 = disabled)</label>
      <input id="fee_usd" type="number" step="0.01" min="0" name="fee_usd" value="{{.FeeUSD}}" required>
      <div class="form-actions"><button type="submit">Save</button></div>
    </form>
  </div>

  <div class="table-container" style="margin-top:2rem;">
    <table class="data-table">
      <thead><tr><th>Applicant</th><th>Shop</th><th>Approved</th><th>Fee status</th></tr></thead>
      <tbody>
      {{if .Applicants}}
        {{range .Applicants}}
        <tr>
          <td><strong>{{.Username}}</strong></td>
          <td>{{.ShopName}}</td>
          <td>{{if .Approved}}<span class="badge badge-success">yes</span>{{else}}<span class="badge badge-muted">no</span>{{end}}</td>
          <td>{{.FeeState}}</td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="4" class="text-muted" style="text-align:center; padding:2rem;">No vendor applications yet.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')
plog("  ✅ vendor_fee + admin_settings templates written")

# ==================================================================
# 4. Wire-ups (verified anchors)
# ==================================================================
plog("\n=== 4. Wiring ===")
# 4a. vendorRow hard gate in product_handlers.go
ph = open("internal/server/product_handlers.go").read()
old_vr = """	if v == nil || !v.Approved {
		return nil, ErrNotFound
	}
	return v, nil"""
new_vr = """	if v == nil || !v.Approved {
		return nil, ErrNotFound
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if !vendorFeeSettled(ctx, pool, v.ID) {
			return nil, ErrNotFound
		}
	}
	return v, nil"""
if "vendorFeeSettled" not in ph and old_vr in ph:
    open("internal/server/product_handlers.go","w").write(ph.replace(old_vr, new_vr, 1))
    plog("  ✅ vendorRow now enforces fee settlement")
else:
    plog("  ⚠️  vendorRow anchor not found or already patched")

# 4b. router registration
rt = open("internal/server/router.go").read()
if "registerVendorFeeRoutes" not in rt:
    rt = rt.replace("a.registerOrderRoutes(r)", "a.registerOrderRoutes(r)\n\ta.registerVendorFeeRoutes(r)", 1)
    open("internal/server/router.go","w").write(rt)
    plog("  ✅ routes registered")

# 4c. fee poller startup
ah = open("internal/server/auth_handlers.go").read()
anchor = "go StartPaymentPoller(context.Background(), pool, NewMoneroProvider())"
if "StartVendorFeePoller" not in ah and anchor in ah:
    ah = ah.replace(anchor, anchor + "\n\t\tgo StartVendorFeePoller(context.Background(), pool, NewMoneroProvider())", 1)
    open("internal/server/auth_handlers.go","w").write(ah)
    plog("  ✅ fee poller started")

# 4d. nav links in layout
lay = open("web/templates/layout.html").read()
if '/vendor/fee' not in lay:
    lay = lay.replace('{{if .IsVendor}}<a href="/vendor/shipping">Shipping</a>{{end}}',
                      '{{if .IsVendor}}<a href="/vendor/shipping">Shipping</a><a href="/vendor/fee">Vendor Fee</a>{{end}}', 1)
    lay = lay.replace('<a href="/admin" class="nav-admin-link">Admin</a>',
                      '<a href="/admin" class="nav-admin-link">Admin</a>\n          <a href="/admin/settings" class="nav-admin-link">Settings</a>', 1)
    open("web/templates/layout.html","w").write(lay)
    plog("  ✅ nav links added")

# ==================================================================
# 5. Gates + commit
# ==================================================================
gates("vendor fee feature")
commit_push("feat(vendors): admin-defined registration fee paid in XMR (settings, payment page, fee poller, vendorRow gate)",
            ["db/migrations/", "internal/server/vendor_fee.go", "internal/server/product_handlers.go",
             "internal/server/router.go", "internal/server/auth_handlers.go",
             "web/templates/page_vendor_fee.html", "web/templates/page_admin_settings.html", "web/templates/layout.html"])
plog("\n✅ Vendor fee feature deployed.")
