#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- 0) ensure eta_days + released_at exist (idempotent) ----
plog("\n=== 0. Ensure schema (eta_days, released_at) ===")
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"],
    input=("ALTER TABLE shipping_options ADD COLUMN IF NOT EXISTS eta_days INT NOT NULL DEFAULT 14;\n"
           "ALTER TABLE orders ADD COLUMN IF NOT EXISTS released_at TIMESTAMPTZ;\n"))
open("db/migrations/0014_shipping_eta_days.up.sql","w").write(
    "ALTER TABLE shipping_options ADD COLUMN IF NOT EXISTS eta_days INT NOT NULL DEFAULT 14;\n"
    "ALTER TABLE orders ADD COLUMN IF NOT EXISTS released_at TIMESTAMPTZ;\n")
open("db/migrations/0014_shipping_eta_days.down.sql","w").write(
    "ALTER TABLE orders DROP COLUMN IF EXISTS released_at;\n"
    "ALTER TABLE shipping_options DROP COLUMN IF EXISTS eta_days;\n")
plog("  ✅ schema ensured")

# ---- 1) shipping_store.go (full overwrite, includes EtaDays) ----
plog("\n=== 1. shipping_store.go ===")
open("internal/server/shipping_store.go","w").write(r'''package server

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ShippingOption is one vendor-defined shipping method a buyer may select.
type ShippingOption struct {
	ID            pgtype.UUID
	VendorID      pgtype.UUID
	Title         string
	Description   string
	PriceUSDCents int64
	Eta           string
	EtaDays       int
	Active        bool
}

const qShippingCols = `id, vendor_id, title, description, price_usd_cents, eta, eta_days, active`

func ShippingListByVendor(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) ([]ShippingOption, error) {
	rows, err := pool.Query(ctx, `SELECT `+qShippingCols+` FROM shipping_options WHERE vendor_id=$1 ORDER BY price_usd_cents, title`, vendorID)
	if err != nil {
		return nil, fmt.Errorf("server: list shipping options: %w", err)
	}
	defer rows.Close()
	var out []ShippingOption
	for rows.Next() {
		var o ShippingOption
		if err := rows.Scan(&o.ID, &o.VendorID, &o.Title, &o.Description, &o.PriceUSDCents, &o.Eta, &o.EtaDays, &o.Active); err != nil {
			return nil, fmt.Errorf("server: scan shipping option: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func ShippingListActiveByVendor(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) ([]ShippingOption, error) {
	rows, err := pool.Query(ctx, `SELECT `+qShippingCols+` FROM shipping_options WHERE vendor_id=$1 AND active ORDER BY price_usd_cents, title`, vendorID)
	if err != nil {
		return nil, fmt.Errorf("server: list active shipping options: %w", err)
	}
	defer rows.Close()
	var out []ShippingOption
	for rows.Next() {
		var o ShippingOption
		if err := rows.Scan(&o.ID, &o.VendorID, &o.Title, &o.Description, &o.PriceUSDCents, &o.Eta, &o.EtaDays, &o.Active); err != nil {
			return nil, fmt.Errorf("server: scan active shipping option: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func ShippingGet(ctx context.Context, pool *pgxpool.Pool, id pgtype.UUID) (*ShippingOption, error) {
	var o ShippingOption
	err := pool.QueryRow(ctx, `SELECT `+qShippingCols+` FROM shipping_options WHERE id=$1`, id).
		Scan(&o.ID, &o.VendorID, &o.Title, &o.Description, &o.PriceUSDCents, &o.Eta, &o.EtaDays, &o.Active)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func ShippingCreate(ctx context.Context, pool *pgxpool.Pool, o ShippingOption) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO shipping_options (vendor_id, title, description, price_usd_cents, eta, eta_days, active)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		o.VendorID, o.Title, o.Description, o.PriceUSDCents, o.Eta, o.EtaDays, o.Active)
	if err != nil {
		return fmt.Errorf("server: create shipping option: %w", err)
	}
	return nil
}

func ShippingToggle(ctx context.Context, pool *pgxpool.Pool, id, vendorID pgtype.UUID) error {
	_, err := pool.Exec(ctx, `UPDATE shipping_options SET active = NOT active, updated_at = now() WHERE id=$1 AND vendor_id=$2`, id, vendorID)
	return err
}

func ShippingDelete(ctx context.Context, pool *pgxpool.Pool, id, vendorID pgtype.UUID) error {
	_, err := pool.Exec(ctx, `DELETE FROM shipping_options WHERE id=$1 AND vendor_id=$2`, id, vendorID)
	return err
}
''')
plog("  ✅ written (EtaDays in struct/cols/scans/insert)")

# ---- 2) shipping_handlers.go (full overwrite: eta_days parse, single-error, detach-delete) ----
plog("\n=== 2. shipping_handlers.go ===")
open("internal/server/shipping_handlers.go","w").write(r'''package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ShippingData struct {
	AuthData
	ShippingOptions []ShippingOption
	Error           string
}

func (a *App) registerShippingRoutes(r chi.Router) {
	vendorOrAdmin := a.RequireRole("vendor", "admin")
	r.Method(http.MethodGet, "/vendor/shipping", vendorOrAdmin(http.HandlerFunc(a.handleShippingList)))
	r.Method(http.MethodPost, "/vendor/shipping", vendorOrAdmin(http.HandlerFunc(a.handleShippingCreate)))
	r.Method(http.MethodPost, "/vendor/shipping/{id}/toggle", vendorOrAdmin(http.HandlerFunc(a.handleShippingToggle)))
	r.Method(http.MethodPost, "/vendor/shipping/{id}/delete", vendorOrAdmin(http.HandlerFunc(a.handleShippingDelete)))
}

func (a *App) shippingPool() (*pgxpool.Pool, bool) {
	p, ok := a.deps.Pool.(*pgxpool.Pool)
	return p, ok
}

func (a *App) handleShippingList(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vrow, err := a.vendorRow(r.Context(), uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	opts, err := ShippingListByVendor(r.Context(), pool, vrow.ID)
	if err != nil {
		writeGenericError(w)
		return
	}
	data := ShippingData{AuthData: a.baseData(r), ShippingOptions: opts}
	// Single render point: layout.html shows .Error / .Flash. Do NOT render again here.
	switch r.URL.Query().Get("error") {
	case "active_in_use":
		data.Error = "Cannot delete: this method is active and referenced by existing orders. Disable it first, then it can be removed."
	case "not_found":
		data.Error = "Shipping option not found."
	}
	if r.URL.Query().Get("deleted") == "1" {
		data.Flash = "Shipping option deleted."
	}
	a.renderAs(w, "vendor_shipping", http.StatusOK, data)
}

func (a *App) handleShippingCreate(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vrow, err := a.vendorRow(r.Context(), uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	eta := strings.TrimSpace(r.FormValue("eta"))
	if len(title) < 2 || len(title) > 80 {
		http.Redirect(w, r, "/vendor/shipping?error=not_found", http.StatusSeeOther)
		return
	}
	switch eta {
	case "fast", "medium", "slow":
	default:
		eta = "medium"
	}
	etaDays, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("eta_days")))
	if etaDays < 1 || etaDays > 60 {
		etaDays = 14
	}
	priceUSD, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("price_usd")), 64)
	if err != nil || priceUSD < 0 {
		http.Redirect(w, r, "/vendor/shipping?error=not_found", http.StatusSeeOther)
		return
	}
	if err := ShippingCreate(r.Context(), pool, ShippingOption{
		VendorID: vrow.ID, Title: title, Description: "",
		PriceUSDCents: int64(priceUSD * 100), Eta: eta, EtaDays: etaDays, Active: true,
	}); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/vendor/shipping", http.StatusSeeOther)
}

func (a *App) handleShippingToggle(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vrow, err := a.vendorRow(r.Context(), uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = ShippingToggle(r.Context(), pool, id, vrow.ID)
	http.Redirect(w, r, "/vendor/shipping", http.StatusSeeOther)
}

// handleShippingDelete: unreferenced -> delete; referenced+disabled -> detach
// (SET NULL on historical orders; shipping_usd_cents already denormalized so
// totals/ledger are unaffected) then delete; referenced+active -> block.
func (a *App) handleShippingDelete(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vrow, err := a.vendorRow(r.Context(), uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var active bool
	if err := pool.QueryRow(r.Context(), `SELECT active FROM shipping_options WHERE id=$1 AND vendor_id=$2`, id, vrow.ID).Scan(&active); err != nil {
		http.Redirect(w, r, "/vendor/shipping?error=not_found", http.StatusSeeOther)
		return
	}
	var usage int
	_ = pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM orders WHERE shipping_option_id=$1`, id).Scan(&usage)
	if usage > 0 {
		if active {
			http.Redirect(w, r, "/vendor/shipping?error=active_in_use", http.StatusSeeOther)
			return
		}
		if _, err := pool.Exec(r.Context(), `UPDATE orders SET shipping_option_id=NULL WHERE shipping_option_id=$1`, id); err != nil {
			writeGenericError(w)
			return
		}
	}
	if err := ShippingDelete(r.Context(), pool, id, vrow.ID); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/vendor/shipping?deleted=1", http.StatusSeeOther)
}
''')
plog("  ✅ written (eta_days parse, detach-delete, single error source)")

# ---- 3) template (full overwrite: eta_days field, no description, NO page error block) ----
plog("\n=== 3. page_vendor_shipping.html ===")
open("web/templates/page_vendor_shipping.html","w").write('''{{template "layout" .}}
{{define "title"}}Shipping Options · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Shipping Options</h1>
    <a href="/vendor/products" class="btn-secondary">← Back to Listings</a>
  </div>
  <p class="lede">Define the shipping methods buyers can select at checkout. Prices are entered in USD (base); buyers see them in their preferred currency. Estimated delivery (days) drives escrow auto-release.</p>

  <div class="auth-card" style="max-width:600px;">
    <h2>Add Shipping Option</h2>
    <form method="post" action="/vendor/shipping" autocomplete="off">
      <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
      <label for="title">Title (2-80 characters)</label>
      <input id="title" name="title" maxlength="80" required placeholder="Standard tracked mail">
      <div class="form-grid">
        <div>
          <label for="price_usd">Price (USD, 0 = free)</label>
          <input id="price_usd" type="number" step="0.01" min="0" name="price_usd" placeholder="5.00" required>
        </div>
        <div>
          <label for="eta_days">Est. delivery (days)</label>
          <input id="eta_days" type="number" min="1" max="60" name="eta_days" value="14" required>
        </div>
        <div>
          <label for="eta">Speed</label>
          <select id="eta" name="eta">
            <option value="fast">Fast</option>
            <option value="medium" selected>Medium</option>
            <option value="slow">Slow</option>
          </select>
        </div>
      </div>
      <div class="form-actions"><button type="submit">Add Option</button></div>
    </form>
  </div>

  {{if .ShippingOptions}}
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Title</th><th>Est. days</th><th>Speed</th><th>Price</th><th>Status</th><th>Actions</th></tr></thead>
      <tbody>
      {{range .ShippingOptions}}
        <tr>
          <td><strong>{{.Title}}</strong></td>
          <td>{{.EtaDays}}d</td>
          <td>{{.Eta}}</td>
          <td>{{fmtFiat .PriceUSDCents $.PreferredCurrency}}</td>
          <td>{{if .Active}}<span class="badge badge-success">Active</span>{{else}}<span class="badge badge-muted">Disabled</span>{{end}}</td>
          <td>
            <form method="post" action="/vendor/shipping/{{.ID}}/toggle" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <button type="submit" class="button secondary btn-sm">{{if .Active}}Disable{{else}}Enable{{end}}</button>
            </form>
            <form method="post" action="/vendor/shipping/{{.ID}}/delete" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <button type="submit" class="btn-danger btn-sm">Delete</button>
            </form>
          </td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </div>
  {{else}}
  <div class="empty-state"><p>No shipping options yet. Add at least one so buyers can choose delivery at checkout.</p></div>
  {{end}}
</section>
{{end}}
''')
plog("  ✅ written (description removed, eta_days added, NO page error block)")

# ---- 4) gates ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass, restarted")

# ---- 5) commit + push ----
plog("\n📦 Commit + push...")
subprocess.run(["git","add","internal/server/shipping_store.go","internal/server/shipping_handlers.go","web/templates/page_vendor_shipping.html","db/migrations/0014_shipping_eta_days.up.sql","db/migrations/0014_shipping_eta_days.down.sql"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(shipping): dedupe error (layout owns it); disabled options detach+delete, active+referenced blocked; numeric eta_days; remove description field"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done.")
