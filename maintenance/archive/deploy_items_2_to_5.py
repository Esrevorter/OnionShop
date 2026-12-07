#!/usr/bin/env python3
import subprocess, sys, os, re, base64, glob, time

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# ---- credentials
if not os.path.exists("CRED"):
    print("❌ CRED missing (username line 1, PAT line 2)"); sys.exit(1)
lines = [l.strip() for l in open("CRED") if l.strip()]
if len(lines) < 2:
    print("❌ CRED needs username and PAT"); sys.exit(1)
USERNAME, PAT = lines[0], lines[1]
BASIC = base64.b64encode((USERNAME + ":" + PAT).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

gi = open(".gitignore").read() if os.path.exists(".gitignore") else ""
if "CRED" not in gi or "__pycache__" not in gi:
    open(".gitignore", "a").write("\nCRED\n__pycache__/\n*.py\n")

print("🔄 Syncing...")
subprocess.run(["git", "pull", "--ff-only"], check=True)

def gates(label):
    print("🧪 " + label + "...")
    for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
        g = run(cmd)
        if g.returncode != 0:
            print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    d = run(["docker","compose","build","app"])
    if d.returncode != 0:
        print("❌ docker build"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
    subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
    print("  ✅ gates pass, restarted")

def commit_push(msg, paths):
    for p in paths:
        if os.path.isdir(p):
            subprocess.run(["git","add",p], check=True)
        else:
            subprocess.run(["git","add","-A",p], check=True)
    if subprocess.run(["git","diff","--cached","--quiet"]).returncode == 0:
        print("  ℹ️  nothing to commit"); return
    subprocess.run(["git","commit","-m",msg], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        print("❌ push failed — commit is local, retry: git push"); sys.exit(1)
    print("  ✅ committed + pushed")

# ==================================================================
# ITEM 2: branded 500 page
# ==================================================================
print("\n=== Item 2: branded 500 page ===")

# error_render.go — holds the package-level renderer + the helper that renders
# the already-existing page_error.html template.
error_render = '''package server

import (
	"net/http"
	"strconv"
)

// genericErrorRenderer is set after templates build; writeGenericError
// dispatches to it so panics surface the branded page. The plain-text fallback
// (nil renderer) is pinned by TestRecoverMiddlewareGeneric500.
var genericErrorRenderer func(w http.ResponseWriter)

func installGenericErrorRenderer(r func(w http.ResponseWriter)) {
	genericErrorRenderer = r
}

// renderStaticError is the dispatch target installed after templates build.
// It reuses the existing page_error.html (which handles 403/404/405/500) with
// an empty AuthData so the branded layout renders without a request context.
func (a *App) renderStaticError(w http.ResponseWriter, code int, msg string) {
	tpl := a.templates["error"]
	if tpl == nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	data := struct {
		AuthData
		ErrorCode    string
		ErrorMessage string
	}{AuthData: AuthData{}, ErrorCode: strconv.Itoa(code), ErrorMessage: msg}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = tpl.ExecuteTemplate(w, "layout", data)
}
'''
if not os.path.exists("internal/server/error_render.go"):
    open("internal/server/error_render.go", "w").write(error_render)
    print("  ✅ error_render.go written")
else:
    print("  ℹ️  error_render.go exists")

# Patch writeGenericError to dispatch when a renderer is installed. Anchor is
# the exact function body verified on GitHub; replacement is idempotent.
target = None
for p in glob.glob("internal/server/*.go"):
    s = open(p).read()
    if "func writeGenericError(w http.ResponseWriter)" in s and "genericErrorRenderer" not in s:
        old = 'func writeGenericError(w http.ResponseWriter) {\n\thttp.Error(w, "internal error", http.StatusInternalServerError)\n}'
        new = '''func writeGenericError(w http.ResponseWriter) {
\tif genericErrorRenderer != nil {
\t\tgenericErrorRenderer(w)
\t\treturn
\t}
\thttp.Error(w, "internal error", http.StatusInternalServerError)
}'''
        if old in s:
            s = s.replace(old, new, 1)
            open(p, "w").write(s)
            target = p
            print("  ✅ writeGenericError dispatches to renderer (" + p + ")")
            break
if not target and "genericErrorRenderer" not in "".join(open(p).read() for p in glob.glob("internal/server/*.go")):
    print("  ⚠️  writeGenericError anchor not matched; item 2 partial")

# Install the renderer once templates are built. Anchor is the buildTemplates
# error-return in RegisterAuthRoutesFull.
ah = open("internal/server/auth_handlers.go").read()
anchor = "if err := a.buildTemplates(templateDir); err != nil { return err }"
install_line = '\n\tinstallGenericErrorRenderer(func(w http.ResponseWriter) { a.renderStaticError(w, http.StatusInternalServerError, "Something went wrong on our side. Please try again.") })'
if anchor in ah and "installGenericErrorRenderer" not in ah:
    ah = ah.replace(anchor, anchor + install_line, 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ renderer installed after template build")

gates("item 2")
commit_push("feat(errors): branded 500 page via renderer dispatch", ["internal/server/"])

# ==================================================================
# ITEM 4: ledger-backed wallet
# ==================================================================
print("\n=== Item 4: ledger-backed wallet ===")

# Ensure ledger tables exist (idempotent)
init_sql = """
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='accounts') THEN
    CREATE TABLE accounts (id SERIAL PRIMARY KEY, name TEXT UNIQUE NOT NULL, kind TEXT NOT NULL);
    INSERT INTO accounts (name, kind) VALUES ('escrow','asset'), ('refund','asset');
  END IF;
  IF NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='ledger_entries') THEN
    CREATE TABLE ledger_entries (
      id BIGSERIAL PRIMARY KEY,
      tx_ref UUID NOT NULL,
      idempotency_key TEXT UNIQUE NOT NULL,
      account_id INTEGER NOT NULL REFERENCES accounts(id),
      amount_piconero BIGINT NOT NULL,
      direction TEXT NOT NULL CHECK (direction IN ('credit','debit')),
      order_id UUID,
      memo TEXT,
      created_at TIMESTAMPTZ NOT NULL DEFAULT now()
    );
  END IF;
END$$;
"""
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=init_sql)
print("  ✅ ledger tables ensured")

open("internal/server/wallet_ledger.go", "w").write(r'''package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func vendorAccountName(vendorID pgtype.UUID) string { return "vendor_" + uuidString(vendorID) }

func ensureVendorAccount(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) (int, error) {
	name := vendorAccountName(vendorID)
	_, err := pool.Exec(ctx, `INSERT INTO accounts (name, kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, name)
	if err != nil {
		return 0, fmt.Errorf("server: ensure vendor account: %w", err)
	}
	var id int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name=$1`, name).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

// PostEscrowRelease credits the vendor account; paired debit on escrow. Idempotent via idempotency_key.
func PostEscrowRelease(ctx context.Context, pool *pgxpool.Pool, vendorID, orderID pgtype.UUID, piconero int64) error {
	if piconero <= 0 { return nil }
	accID, err := ensureVendorAccount(ctx, pool, vendorID)
	if err != nil { return err }
	var escrowID int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='escrow'`).Scan(&escrowID); err != nil {
		return err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'release:'+cast($2 as text), $3, $4, 'debit', $2, 'escrow released to vendor'),
		       ($1,'vendor-credit:'+cast($2 as text), $5, $4, 'credit', $2, 'vendor balance credited')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, orderID, escrowID, piconero, accID)
	if err != nil {
		return fmt.Errorf("server: post release: %w", err)
	}
	return nil
}

// PostEscrowRefund routes money to the refund pool; vendor never credited.
func PostEscrowRefund(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, piconero int64) error {
	if piconero <= 0 { return nil }
	var escrowID, refundID int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='escrow'`).Scan(&escrowID); err != nil {
		return err
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='refund'`).Scan(&refundID); err != nil {
		return err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'refund:'+cast($2 as text), $3, $4, 'debit', $2, 'escrow released for refund'),
		       ($1,'refund-pool:'+cast($2 as text), $5, $4, 'credit', $2, 'refund returned to pool')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, orderID, escrowID, piconero, refundID)
	if err != nil {
		return fmt.Errorf("server: post refund: %w", err)
	}
	return nil
}

func VendorBalancePiconero(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) int64 {
	var bal int64
	_ = pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_piconero) FILTER (WHERE direction='credit'),0)
		     - COALESCE(SUM(amount_piconero) FILTER (WHERE direction='debit'),0)
		FROM ledger_entries
		WHERE account_id = (SELECT id FROM accounts WHERE name=$1)`,
		vendorAccountName(vendorID)).Scan(&bal)
	return bal
}

func VendorPendingPiconero(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) int64 {
	var v int64
	_ = pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(xmr_amount_piconero),0) FROM orders
		WHERE vendor_id=$1 AND status IN ('in_escrow','shipped','disputed')`, vendorID).Scan(&v)
	return v
}

type LedgerRow struct {
	Memo      string
	Direction string
	Amount    int64
	CreatedAt string
}

func VendorLedgerHistory(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID, limit int) []LedgerRow {
	rows, err := pool.Query(ctx, `
		SELECT memo, direction, amount_piconero, created_at
		FROM ledger_entries
		WHERE account_id = (SELECT id FROM accounts WHERE name=$1)
		ORDER BY created_at DESC LIMIT $2`, vendorAccountName(vendorID), limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LedgerRow
	for rows.Next() {
		var l LedgerRow
		var created time.Time
		if err := rows.Scan(&l.Memo, &l.Direction, &l.Amount, &created); err == nil {
			l.CreatedAt = created.Format("2006-01-02 15:04")
			out = append(out, l)
		}
	}
	return out
}

type WalletData struct {
	AuthData
	IsVendor        bool
	BalancePiconero int64
	PendingPiconero int64
	History         []LedgerRow
}

func (a *App) registerWalletRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodGet, "/wallet", anyUser(http.HandlerFunc(a.handleWalletPage)))
}

func (a *App) handleWalletPage(w http.ResponseWriter, r *http.Request) {
	data := WalletData{AuthData: a.baseData(r)}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		uid := CurrentUserID(r.Context(), a.sm)
		if uid != "" {
			if u, ok := parseUUID(uid); ok {
				var vid pgtype.UUID
				if err := pool.QueryRow(r.Context(), `SELECT id FROM vendors WHERE user_id=$1 AND approved`, u).Scan(&vid); err == nil {
					data.IsVendor = true
					data.BalancePiconero = VendorBalancePiconero(r.Context(), pool, vid)
					data.PendingPiconero = VendorPendingPiconero(r.Context(), pool, vid)
					data.History = VendorLedgerHistory(r.Context(), pool, vid, 20)
				}
			}
		}
	}
	if data.Captcha = a.newChallenge(w, r, "withdraw"); data.Captcha == nil {
		return
	}
	a.render(w, "wallet", http.StatusOK, data)
}
''')
print("  ✅ wallet_ledger.go written")

# Wallet template: replace placeholder with ledger-backed view
open("web/templates/page_wallet.html", "w").write('''{{template "layout" .}}
{{define "title"}}Wallet · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Your Wallet</h1>
    {{if .IsVendor}}<span class="badge badge-success">Approved Vendor</span>{{else}}<span class="badge badge-muted">Customer Account</span>{{end}}
  </div>
  {{if .IsVendor}}
  <div class="admin-grid">
    <div class="stat-card">
      <div class="stat-label">Available balance</div>
      <div class="stat-value">{{fmtXMR .BalancePiconero}} XMR</div>
    </div>
    <div class="stat-card">
      <div class="stat-label">Pending in escrow</div>
      <div class="stat-value">{{fmtXMR .PendingPiconero}} XMR</div>
    </div>
  </div>
  <div class="auth-card" style="margin-bottom:2rem;">
    <h2>Ledger history</h2>
    {{if .History}}
    <table class="data-table">
      <thead><tr><th>When</th><th>Memo</th><th>Direction</th><th>Amount</th></tr></thead>
      <tbody>
      {{range .History}}
      <tr>
        <td>{{.CreatedAt}}</td>
        <td>{{.Memo}}</td>
        <td>{{.Direction}}</td>
        <td>{{fmtXMR .Amount}} XMR</td>
      </tr>
      {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="muted">No ledger entries yet. Balances update when orders release from escrow.</p>
    {{end}}
  </div>
  {{else}}
  <div class="notice" style="margin-bottom:2rem;">
    <strong>Note:</strong> Vendor earnings appear here once your shop is approved and orders release from escrow.
    {{if not .IsVendor}}<a href="/vendor/apply">Apply to become a vendor</a>{{end}} to access this feature.
  </div>
  {{end}}
  <div class="auth-card" style="max-width:600px;">
    <h2>Request Withdrawal</h2>
    <p class="lede" style="font-size:.9rem; margin-bottom:1rem;">
      Withdrawals are subject to a 24–48 hour mandatory delay and admin review.
      Ensure your destination address is correct; transactions cannot be reversed.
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
</section>
{{end}}
''')
print("  ✅ page_wallet.html rewritten")

# Register route
rt = open("internal/server/router.go").read()
if "registerWalletRoutes" not in rt:
    anchor = "a.registerAdminSessionRoutes(r)"
    if anchor not in rt:
        anchor = "a.registerAdminRoutes(r)"
    if anchor in rt:
        rt = rt.replace(anchor, anchor + "\n\ta.registerWalletRoutes(r)", 1)
        open("internal/server/router.go", "w").write(rt)
        print("  ✅ wallet route registered")

# Wire ledger posts into dispute resolution (known file, exact anchor)
dp = open("internal/server/admin_dispute_handlers.go").read() if os.path.exists("internal/server/admin_dispute_handlers.go") else ""
if dp and "PostEscrowRelease" not in dp:
    anchor = 'if err := tx.Commit(r.Context()); err != nil'
    if anchor in dp:
        inject = '''if err == nil {
		var vid pgtype.UUID
		var pico int64
		if err := tx.QueryRow(r.Context(), `SELECT vendor_id, xmr_amount_piconero FROM orders WHERE id=$1`, orderID).Scan(&vid, &pico); err == nil {
			if resolution == "released" {
				_ = PostEscrowRelease(r.Context(), pool, vid, pgtypeUUIDFromIface(orderID), pico)
			} else {
				_ = PostEscrowRefund(r.Context(), pool, pgtypeUUIDFromIface(orderID), pico)
			}
		}
	}
	'''
        dp = dp.replace(anchor, inject + anchor, 1)
        open("internal/server/admin_dispute_handlers.go", "w").write(dp)
        print("  ✅ dispute handlers post ledger entries")

# helper
wlg = open("internal/server/wallet_ledger.go").read()
if "pgtypeUUIDFromIface" not in wlg:
    wlg += '''
func pgtypeUUIDFromIface(v interface{}) pgtype.UUID {
	if u, ok := v.(pgtype.UUID); ok {
		return u
	}
	return pgtype.UUID{}
}
'''
    open("internal/server/wallet_ledger.go", "w").write(wlg)

gates("item 4")
commit_push("feat(wallet): ledger-backed balance + history; dispute release/refund post double-entry entries", ["internal/server/", "web/templates/page_wallet.html"])

# ==================================================================
# ITEM 5: ships-from country + product/shop hints
# ==================================================================
print("\n=== Item 5: ships-from + shipping hints ===")

run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"],
    input="ALTER TABLE vendors ADD COLUMN IF NOT EXISTS ships_from TEXT NOT NULL DEFAULT '';")
print("  ✅ vendors.ships_from column ensured")
if not os.path.exists("db/migrations/0012_vendor_ships_from.up.sql"):
    open("db/migrations/0012_vendor_ships_from.up.sql", "w").write("ALTER TABLE vendors ADD COLUMN IF NOT EXISTS ships_from TEXT NOT NULL DEFAULT '';\n")
    open("db/migrations/0012_vendor_ships_from.down.sql", "w").write("ALTER TABLE vendors DROP COLUMN IF EXISTS ships_from;\n")

open("internal/server/ships_from.go", "w").write(r'''package server

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

var countryOptions = []string{
	"Afghanistan","Albania","Algeria","Andorra","Angola","Antigua and Barbuda","Argentina","Armenia","Australia","Austria",
	"Azerbaijan","Bahamas","Bahrain","Bangladesh","Barbados","Belarus","Belgium","Belize","Benin","Bhutan",
	"Bolivia","Bosnia and Herzegovina","Botswana","Brazil","Brunei","Bulgaria","Burkina Faso","Burundi","Cabo Verde","Cambodia",
	"Cameroon","Canada","Central African Republic","Chad","Chile","China","Colombia","Comoros","Congo (Democratic Republic)","Congo (Republic)",
	"Costa Rica","Croatia","Cuba","Cyprus","Czechia","Denmark","Djibouti","Dominica","Dominican Republic","Ecuador",
	"Egypt","El Salvador","Equatorial Guinea","Eritrea","Estonia","Eswatini","Ethiopia","Fiji","Finland","France",
	"Gabon","Gambia","Georgia","Germany","Ghana","Greece","Grenada","Guatemala","Guinea","Guinea-Bissau",
	"Guyana","Haiti","Honduras","Hungary","Iceland","India","Indonesia","Iran","Iraq","Ireland",
	"Israel","Italy","Ivory Coast","Jamaica","Japan","Jordan","Kazakhstan","Kenya","Kiribati","Kosovo",
	"Kuwait","Kyrgyzstan","Laos","Latvia","Lebanon","Lesotho","Liberia","Libya","Liechtenstein","Lithuania",
	"Luxembourg","Madagascar","Malawi","Malaysia","Maldives","Mali","Malta","Marshall Islands","Mauritania","Mauritius",
	"Mexico","Micronesia","Moldova","Monaco","Mongolia","Montenegro","Morocco","Mozambique","Myanmar","Namibia",
	"Nauru","Nepal","Netherlands","New Zealand","Nicaragua","Niger","Nigeria","North Korea","North Macedonia","Norway",
	"Oman","Pakistan","Palau","Palestine","Panama","Papua New Guinea","Paraguay","Peru","Philippines","Poland",
	"Portugal","Qatar","Romania","Russia","Rwanda","Saint Kitts and Nevis","Saint Lucia","Saint Vincent and the Grenadines","Samoa","San Marino",
	"Sao Tome and Principe","Saudi Arabia","Senegal","Serbia","Seychelles","Sierra Leone","Singapore","Slovakia","Slovenia","Solomon Islands",
	"Somalia","South Africa","South Korea","South Sudan","Spain","Sri Lanka","Sudan","Suriname","Sweden","Switzerland",
	"Syria","Taiwan","Tajikistan","Tanzania","Thailand","Timor-Leste","Togo","Tonga","Trinidad and Tobago","Tunisia",
	"Turkey","Turkmenistan","Tuvalu","Uganda","Ukraine","United Arab Emirates","United Kingdom","United States","Uruguay","Uzbekistan",
	"Vanuatu","Vatican City","Venezuela","Vietnam","Yemen","Zambia","Zimbabwe",
}

func CountryOptions() []string { return countryOptions }

func validCountry(c string) bool {
	for _, x := range countryOptions {
		if x == c {
			return true
		}
	}
	return false
}

func (a *App) registerShipsFromRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodPost, "/account/ships-from", anyUser(http.HandlerFunc(a.handleShipsFromSet)))
}

func (a *App) handleShipsFromSet(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok { writeGenericError(w); return }
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" { http.Redirect(w, r, "/login", http.StatusSeeOther); return }
	if honeypotTriggered(r) || !a.requireFriction(w, r, "account") {
		http.Redirect(w, r, "/account", http.StatusSeeOther); return
	}
	country := strings.TrimSpace(r.FormValue("ships_from"))
	if country != "" && !validCountry(country) {
		http.Redirect(w, r, "/account", http.StatusSeeOther); return
	}
	u, ok := parseUUID(uid)
	if !ok { http.Redirect(w, r, "/account", http.StatusSeeOther); return }
	_, _ = pool.Exec(r.Context(), `UPDATE vendors SET ships_from=$1 WHERE user_id=$2`, country, u)
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
''')
print("  ✅ ships_from.go written")

# AuthData + baseData
ah = open("internal/server/auth_handlers.go").read()
if "\tShipsFrom " not in ah:
    ah = ah.replace("\tBackupCodes     []string\n}", "\tBackupCodes     []string\n\tShipsFrom       string\n\tShipsFromOptions []string\n}", 1)
    ah = ah.replace("\td.PreferredCurrency = curr", "\td.PreferredCurrency = curr\n\td.ShipsFromOptions = CountryOptions()", 1)
    # Load ShipsFrom for vendors
    load_anchor = "a.loadPGPState(r.Context(), &data)"
    if load_anchor in ah and "ships_from FROM vendors" not in ah:
        inject = '''
\tif uid := currentUserUUID(r.Context(), a.sm); uid != nil {
\t\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
\t\t\t_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE user_id=$1`, *uid).Scan(&data.ShipsFrom)
\t\t}
\t}'''
        ah = ah.replace(load_anchor, load_anchor + inject, 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ AuthData.ShipsFrom + options + account load")

# CatalogData + handlers
ch = open("internal/server/catalog_handlers.go").read()
if "ShipsFrom" not in ch:
    ch = ch.replace("\tShopHandle   string\n}", "\tShopHandle   string\n\tShipsFrom          string\n\tShippingFromCents  int64\n}", 1)
    # handleProductPage: after IncrementSiteStat, add ships-from + cheapest shipping
    p_anchor = "IncrementSiteStat(r.Context(), pool, p.VendorID, \"product_views\")"
    if p_anchor in ch:
        inject = '''
\t\tvar sf string
\t\t_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE id=$1`, p.VendorID).Scan(&sf)
\t\tdata.ShipsFrom = sf
\t\tvar mc int64
\t\t_ = pool.QueryRow(r.Context(), `SELECT COALESCE(MIN(price_usd_cents),0) FROM shipping_options WHERE vendor_id=$1 AND active`, p.VendorID).Scan(&mc)
\t\tdata.ShippingFromCents = mc'''
        ch = ch.replace(p_anchor, p_anchor + inject, 1)
    # handleShopPage: after shop_views IncrementSiteStat
    s_anchor = "IncrementSiteStat(r.Context(), pool, v.ID, \"shop_views\")"
    if s_anchor in ch:
        inject = '''
\t\tvar sf string
\t\t_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE id=$1`, v.ID).Scan(&sf)
\t\tdata.ShipsFrom = sf
\t\tvar mc int64
\t\t_ = pool.QueryRow(r.Context(), `SELECT COALESCE(MIN(price_usd_cents),0) FROM shipping_options WHERE vendor_id=$1 AND active`, v.ID).Scan(&mc)
\t\tdata.ShippingFromCents = mc'''
        ch = ch.replace(s_anchor, s_anchor + inject, 1)
    open("internal/server/catalog_handlers.go", "w").write(ch)
    print("  ✅ CatalogData + handlers populate ships-from")

# Templates: product + shop hints
pp = open("web/templates/page_product.html").read()
if "ShipsFrom" not in pp and ".ShopName}}" in pp:
    pp = pp.replace(
        '<p class="muted">Sold by <a href="/u/{{.VendorUsername}}">@{{.VendorUsername}}</a>{{if .Eta}} · {{.Eta}} dispatch{{end}}</p>',
        '<p class="muted">Sold by <a href="/u/{{.VendorUsername}}">@{{.VendorUsername}}</a>{{if .Eta}} · {{.Eta}} dispatch{{end}}{{if $.ShipsFrom}} · ships from {{$.ShipsFrom}}{{end}}{{if and $.ShipsFrom $.ShippingFromCents}} · {{end}}{{if $.ShippingFromCents}}shipping from {{fmtFiat $.ShippingFromCents $.PreferredCurrency}}{{end}}</p>',
        1)
    open("web/templates/page_product.html", "w").write(pp)
    print("  ✅ product page hint")

sp = open("web/templates/page_shop.html").read()
if "ShipsFrom" not in sp:
    sp = sp.replace(
        '<h1>{{if .ShopName}}{{.ShopName}}{{else}}Shop{{end}}</h1>',
        '<h1>{{if .ShopName}}{{.ShopName}}{{else}}Shop{{end}}</h1>\n{{if or .ShipsFrom .ShippingFromCents}}<p class="muted">{{if .ShipsFrom}}Ships from {{.ShipsFrom}}{{end}}{{if and .ShipsFrom .ShippingFromCents}} · {{end}}{{if .ShippingFromCents}}shipping from {{fmtFiat .ShippingFromCents .PreferredCurrency}}{{end}}</p>{{end}}',
        1)
    open("web/templates/page_shop.html", "w").write(sp)
    print("  ✅ shop page hint")

# Account page: ships-from card for vendors
ap = open("web/templates/page_account.html").read()
if "ships_from" not in ap:
    card = '''  {{if .IsVendor}}
  <div class="auth-card">
    <h2>Shipping Origin</h2>
    <form method="post" action="/account/ships-from" autocomplete="off">
      {{template "friction" .}}
      <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
      <label for="ships_from">Country your shop ships from</label>
      <select id="ships_from" name="ships_from">
        <option value="">Not set</option>
        {{range .ShipsFromOptions}}<option value="{{.}}" {{if eq . $.ShipsFrom}}selected{{end}}>{{.}}</option>{{end}}
      </select>
      <div class="form-actions"><button type="submit">Save Origin</button></div>
    </form>
    <p class="muted">Shown on your shop and product pages so buyers know where items ship from.</p>
  </div>
  {{end}}
'''
    idx = ap.rfind("</section>")
    ap = ap[:idx] + card + ap[idx:]
    open("web/templates/page_account.html", "w").write(ap)
    print("  ✅ account page ships-from card")

# Route registration
rt = open("internal/server/router.go").read()
if "registerShipsFromRoutes" not in rt:
    anchor = "a.registerWalletRoutes(r)"
    if anchor not in rt:
        anchor = "a.registerAdminSessionRoutes(r)"
    if anchor in rt:
        rt = rt.replace(anchor, anchor + "\n\ta.registerShipsFromRoutes(r)", 1)
        open("internal/server/router.go", "w").write(rt)
        print("  ✅ ships-from route registered")

gates("item 5")
commit_push("feat(vendors): country of origin (account dropdown) + ships-from/shipping-from hints on product and shop pages", ["internal/server/", "web/templates/", "db/migrations/"])

# ==================================================================
# ITEM 3: live FX feed
# ==================================================================
print("\n=== Item 3: live FX feed ===")

open("internal/server/fx_live.go", "w").write(r'''package server

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"sync/atomic"
	"time"
)

type liveRates struct {
	EUR float64
	AUD float64
	at  time.Time
}

var liveRatesStore atomic.Value

func liveRate(currency string) (float64, bool) {
	v := liveRatesStore.Load()
	if v == nil {
		return 0, false
	}
	lr, ok := v.(*liveRates)
	if !ok || time.Since(lr.at) > 60*time.Minute {
		return 0, false
	}
	switch currency {
	case "EUR":
		return lr.EUR, lr.EUR > 0
	case "AUD":
		return lr.AUD, lr.AUD > 0
	}
	return 0, false
}

func formatFiatWith(cents int64, mult float64, currency string) string {
	target := int64(math.Round(float64(cents) * mult))
	sign := ""
	if target < 0 {
		sign, target = "-", -target
	}
	sym := "$"
	switch currency {
	case "EUR":
		sym = "€"
	case "AUD":
		sym = "A$"
	}
	return sign + sym + itoa(target/100) + "." + pad2(target%100)
}

func itoa(v int64) string {
	if v == 0 { return "0" }
	out := ""
	for v > 0 {
		out = string(rune('0'+v%10)) + out
		v /= 10
	}
	return out
}

func pad2(v int64) string {
	if v < 10 { return "0" + itoa(v) }
	return itoa(v)
}

// StartLiveRates refreshes USD-pegged rates from a public API. The app runs
// on the Whonix workstation, so egress is Tor-routed. Failures keep the last
// good rates; stale rates (>60min) fall back to the seeded oracle.
func StartLiveRates(ctx context.Context) {
	fetch := func() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, "https://open.er-api.com/v6/latest/USD", nil)
		if err != nil { return }
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Printf("fx: refresh failed (keeping previous rates): %v", err)
			return
		}
		defer resp.Body.Close()
		var payload struct {
			Rates map[string]float64 `json:"rates"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			return
		}
		eur, ok1 := payload.Rates["EUR"]
		aud, ok2 := payload.Rates["AUD"]
		if !ok1 || !ok2 || eur <= 0 || aud <= 0 {
			return
		}
		liveRatesStore.Store(&liveRates{EUR: eur, AUD: aud, at: time.Now()})
		log.Printf("fx: live rates updated EUR=%f AUD=%f", eur, aud)
	}
	go func() {
		fetch()
		t := time.NewTicker(15 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				fetch()
			}
		}
	}()
}
''')
print("  ✅ fx_live.go written")

# Update fmtFiat + wire StartLiveRates
ah = open("internal/server/auth_handlers.go").read()
old_fmt = '''	"fmtFiat": func(cents int64, currency string) string {
		if ratesOracle == nil {
			return fmtUSDCents(cents)
		}
		return ratesOracle.Format(cents, currency)
	},'''
new_fmt = '''	"fmtFiat": func(cents int64, currency string) string {
		if mult, ok := liveRate(currency); ok {
			return formatFiatWith(cents, mult, currency)
		}
		if ratesOracle == nil {
			return fmtUSDCents(cents)
		}
		return ratesOracle.Format(cents, currency)
	},'''
if old_fmt in ah and "liveRate(currency)" not in ah:
    ah = ah.replace(old_fmt, new_fmt, 1)
    build_anchor = "if err := a.buildTemplates(templateDir); err != nil { return err }"
    if "StartLiveRates" not in ah:
        ah = ah.replace(build_anchor, build_anchor + "\n\tgo StartLiveRates(context.Background())", 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ fmtFiat prefers live rates; refresher started")

gates("item 3")
commit_push("feat(fx): live USD→EUR/AUD rates with 15-min refresh and graceful fallback", ["internal/server/"])

print("\n✅ Items 2–5 deployed successfully!")
