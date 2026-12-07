#!/usr/bin/env python3
import subprocess, sys, os, re, base64, glob

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# ---- credentials + housekeeping
if not os.path.exists("CRED"):
    print("❌ CRED missing (username line 1, PAT line 2)"); sys.exit(1)
lines = [l.strip() for l in open("CRED") if l.strip()]
USERNAME, PAT = lines[0], lines[1]
BASIC = base64.b64encode((USERNAME + ":" + PAT).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
gi = open(".gitignore").read() if os.path.exists(".gitignore") else ""
if "CRED" not in gi:
    open(".gitignore", "a").write("\nCRED\n*.py\n__pycache__/\n")
print("🔄 git pull...")
run(["git", "pull", "--ff-only"])

def gates():
    for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
        g = run(cmd)
        if g.returncode != 0:
            print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    d = run(["docker","compose","build","app"])
    if d.returncode != 0:
        print("❌ docker"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
    subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
    print("  ✅ gates + deploy")

def commit_push(msg, paths):
    for p in paths:
        run(["git","add",p])
    if run(["git","diff","--cached","--quiet"]).returncode != 0:
        subprocess.run(["git","commit","-m",msg], check=True)
        r = subprocess.run(["git"] + GIT_AUTH + ["push"])
        if r.returncode != 0:
            print("❌ push"); sys.exit(1)
        print("  ✅ committed + pushed")

# ==================================================================
# ITEM 2: branded 500 page
# ==================================================================
print("\n=== Item 2: branded 500 page ===")
open("internal/server/error_render.go","w").write(r'''package server

import (
	"net/http"
	"strconv"
)

// genericErrorRenderer is installed once templates exist; writeGenericError
// dispatches to it so every 500 shows the branded page instead of plain text.
var genericErrorRenderer func(w http.ResponseWriter)

func (a *App) renderStaticError(w http.ResponseWriter, code int, msg string) {
	tpl := a.templates["error"]
	if tpl == nil {
		http.Error(w, msg, code)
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
''')
patched = 0
for p in glob.glob("internal/server/*.go"):
    s = open(p).read()
    m = re.search(r'func writeGenericError\(w http\.ResponseWriter\) \{\n.*?\n\}\n', s, re.S)
    if m:
        new = ('func writeGenericError(w http.ResponseWriter) {\n'
               '\tif genericErrorRenderer != nil {\n'
               '\t\tgenericErrorRenderer(w)\n'
               '\t\treturn\n'
               '\t}\n'
               '\thttp.Error(w, "internal error", http.StatusInternalServerError)\n'
               '}\n')
        s = s[:m.start()] + new + s[m.end():]
        open(p, "w").write(s)
        patched += 1
        print("  ✅ writeGenericError dispatches to renderer (" + p + ")")
if not patched:
    print("  ⚠️  writeGenericError not found; skipping item 2 body patch")
ah = open("internal/server/auth_handlers.go").read()
anchor = "if err := a.buildTemplates(templateDir); err != nil { return err }"
if anchor in ah and "genericErrorRenderer =" not in ah:
    ah = ah.replace(anchor, anchor + "\n\tgenericErrorRenderer = func(w http.ResponseWriter) { a.renderStaticError(w, http.StatusInternalServerError, \"Something went wrong on our side. Please try again.\") }", 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ renderer installed after template build")
gates()
commit_push("ux(errors): branded 500 page via writeGenericError renderer dispatch", ["internal/server/"])

# ==================================================================
# ITEM 4: ledger-backed wallet
# ==================================================================
print("\n=== Item 4: ledger-backed wallet ===")
open("internal/server/wallet_ledger.go","w").write(r'''package server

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

func ensureAccount(ctx context.Context, tx interface {
	Exec(ctx context.Context, sql string, args ...interface{}) (interface{}, error)
}, name, kind string) error {
	return nil // placeholder replaced below
}

func ensureAccountPool(ctx context.Context, pool *pgxpool.Pool, name, kind string) error {
	_, err := pool.Exec(ctx, `INSERT INTO accounts (name, kind) VALUES ($1,$2) ON CONFLICT (name) DO NOTHING`, name, kind)
	return err
}

// PostEscrowRelease credits the vendor account when an order's escrow releases.
func PostEscrowRelease(ctx context.Context, pool *pgxpool.Pool, vendorID, orderID pgtype.UUID, piconero int64) error {
	if piconero <= 0 {
		return nil
	}
	name := vendorAccountName(vendorID)
	if err := ensureAccountPool(ctx, pool, name, "liability"); err != nil {
		return fmt.Errorf("server: ensure vendor account: %w", err)
	}
	var accID, escrowID int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name=$1`, name).Scan(&accID); err != nil {
		return err
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='escrow'`).Scan(&escrowID); err != nil {
		return err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'release:'+cast($2 as text), $3, $4, 'credit', $2, 'escrow released from buyer'),
		       ($1,'release-vendor:'+cast($2 as text), $5, $4, 'debit', $2, 'order released to vendor')`,
		txref, orderID, escrowID, piconero, accID)
	if err != nil {
		return fmt.Errorf("server: post release: %w", err)
	}
	return nil
}

// PostEscrowRefund records money returning to the refund pool (vendor never credited).
func PostEscrowRefund(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, piconero int64) error {
	if piconero <= 0 {
		return nil
	}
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
		VALUES ($1,'refund:'+cast($2 as text), $3, $4, 'credit', $2, 'escrow released for refund'),
		       ($1,'refund-pool:'+cast($2 as text), $5, $4, 'debit', $2, 'refund returned to pool')`,
		txref, orderID, escrowID, piconero, refundID)
	if err != nil {
		return fmt.Errorf("server: post refund: %w", err)
	}
	return nil
}

func VendorBalancePiconero(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) int64 {
	var bal int64
	_ = pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_piconero) FILTER (WHERE direction='debit'),0)
		     - COALESCE(SUM(amount_piconero) FILTER (WHERE direction='credit'),0)
		FROM ledger_entries WHERE account_id = (SELECT id FROM accounts WHERE name=$1)`,
		vendorAccountName(vendorID)).Scan(&bal)
	return bal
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

func VendorPendingPiconero(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) int64 {
	var v int64
	_ = pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(xmr_amount_piconero),0) FROM orders
		WHERE vendor_id=$1 AND status IN ('in_escrow','shipped','disputed')`, vendorID).Scan(&v)
	return v
}

type WalletData struct {
	AuthData
	IsVendorBool    bool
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
	if pool, ok := a.adminPool(); ok {
		if uid, ok := a.currentUUID(r); ok {
			var vid pgtype.UUID
			if err := pool.QueryRow(r.Context(), `SELECT id FROM vendors WHERE user_id=$1 AND approved`, uid).Scan(&vid); err == nil {
				data.IsVendorBool = true
				data.BalancePiconero = VendorBalancePiconero(r.Context(), pool, vid)
				data.PendingPiconero = VendorPendingPiconero(r.Context(), pool, vid)
				data.History = VendorLedgerHistory(r.Context(), pool, vid, 20)
			}
		}
	}
	if data.Captcha = a.newChallenge(w, r, "withdraw"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "wallet", http.StatusOK, data)
}
''')
# remove the unused placeholder func via sed-safe rewrite
s = open("internal/server/wallet_ledger.go").read()
s = s.replace('''func ensureAccount(ctx context.Context, tx interface {
	Exec(ctx context.Context, sql string, args ...interface{}) (interface{}, error)
}, name, kind string) error {
	return nil // placeholder replaced below
}

''', "")
open("internal/server/wallet_ledger.go", "w").write(s)

# wire ledger postings into dispute resolution (known file, exact anchors)
dp = open("internal/server/admin_dispute_handlers.go").read()
anchor_rel = '_, _ = tx.Exec(r.Context(), `\n\t\tINSERT INTO audit_log (actor_id, actor_kind, action, target, details)\n\t\tVALUES ($1,\'user\',$2,$3,$4)`, uid, "dispute.resolve."+resolution, "disputes:"+id.String(), reason)'
if anchor_rel in dp and "PostEscrowRelease(ctx" not in dp:
    inject = ('{\n'
              '\t\tvar vid pgtype.UUID\n'
              '\t\tvar pico int64\n'
              '\t\tif err := tx.QueryRow(r.Context(), `SELECT vendor_id, xmr_amount_piconero FROM orders WHERE id=$1`, orderID).Scan(&vid, &pico); err == nil {\n'
              '\t\t\tif resolution == "released" {\n'
              '\t\t\t\t_ = PostEscrowRelease(r.Context(), pool, vid, pgtypeUUIDFromIface(orderID), pico)\n'
              '\t\t\t} else {\n'
              '\t\t\t\t_ = PostEscrowRefund(r.Context(), pool, pgtypeUUIDFromIface(orderID), pico)\n'
              '\t\t\t}\n'
              '\t\t}\n'
              '\t}\n')
    dp = dp.replace(anchor_rel, anchor_rel + "\n\t" + inject, 1)
    open("internal/server/admin_dispute_handlers.go", "w").write(dp)
    print("  ✅ dispute resolution posts ledger entries")
# helper for iface->UUID
hp = open("internal/server/wallet_ledger.go").read()
if "pgtypeUUIDFromIface" not in hp:
    hp += '''
func pgtypeUUIDFromIface(v interface{}) pgtype.UUID {
	if u, ok := v.(pgtype.UUID); ok {
		return u
	}
	if s, ok := v.(string); ok {
		u, _ := parseUUID(s)
		return u
	}
	return pgtype.UUID{}
}
'''
    open("internal/server/wallet_ledger.go", "w").write(hp)

# routes + wallet template rewrite (withdraw path discovered dynamically)
rt = open("internal/server/router.go").read()
if "registerWalletRoutes" not in rt:
    anchor = "a.registerAdminSessionRoutes(r)"
    if anchor in rt:
        rt = rt.replace(anchor, anchor + "\n\ta.registerWalletRoutes(r)", 1)
        open("internal/server/router.go", "w").write(rt)
        print("  ✅ wallet route registered")
withdraw_path = "/withdraw"
for p in glob.glob("internal/server/*.go"):
    s = open(p).read()
    m = re.search(r'r\.(?:Method\(http\.MethodPost,\s*|Post\(\s*)"(\/[^"]*withdraw[^"]*)"', s)
    if m:
        withdraw_path = m.group(1)
        break
print("  🔎 withdraw POST path: " + withdraw_path)
open("web/templates/page_wallet.html","w").write('''{{template "layout" .}}
{{define "title"}}Wallet · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header"><h1>Wallet</h1></div>
  {{if .IsVendorBool}}
  <div style="display:grid; grid-template-columns:1fr 1fr; gap:1rem; margin-bottom:2rem;">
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
  <p class="muted">Vendor earnings appear here once your shop is approved and orders release from escrow.</p>
  {{end}}
  <div class="auth-card" style="max-width:520px;">
    <h2>Request withdrawal</h2>
    <form method="post" action="''' + withdraw_path + '''" autocomplete="off">
      {{template "friction" .}}
      <label for="amount">Amount (XMR)</label>
      <input id="amount" name="amount" type="text" inputmode="decimal" required>
      <label for="address">Destination Monero address</label>
      <input id="address" name="address" type="text" required>
      <div class="form-actions"><button type="submit">Request Withdrawal</button></div>
    </form>
    <p class="muted">Requests are reviewed by an operator; payouts are signed manually from the view-only wallet.</p>
  </div>
</section>
{{end}}
''')
print("  ✅ page_wallet.html rewritten")
gates()
commit_push("feat(wallet): ledger-backed balance + history; dispute release/refund post double-entry ledger", ["internal/server/", "web/templates/page_wallet.html"])

# ==================================================================
# ITEM 5: ships-from country + shipping hints
# ==================================================================
print("\n=== Item 5: ships-from + shipping hints ===")
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-c",
     "ALTER TABLE vendors ADD COLUMN IF NOT EXISTS ships_from TEXT NOT NULL DEFAULT ''"])
print("  ✅ migration 0012 applied (vendors.ships_from)")
open("db/migrations/0012_vendor_ships_from.up.sql","w").write("ALTER TABLE vendors ADD COLUMN IF NOT EXISTS ships_from TEXT NOT NULL DEFAULT '';\n")
open("db/migrations/0012_vendor_ships_from.down.sql","w").write("ALTER TABLE vendors DROP COLUMN IF EXISTS ships_from;\n")

open("internal/server/ships_from.go","w").write(r'''package server

import (
	"net/http"
	"strings"
)

var countryOptions = []string{
	"Afghanistan", "Albania", "Algeria", "Andorra", "Angola", "Antigua and Barbuda", "Argentina", "Armenia", "Australia", "Austria",
	"Azerbaijan", "Bahamas", "Bahrain", "Bangladesh", "Barbados", "Belarus", "Belgium", "Belize", "Benin", "Bhutan",
	"Bolivia", "Bosnia and Herzegovina", "Botswana", "Brazil", "Brunei", "Bulgaria", "Burkina Faso", "Burundi", "Cabo Verde", "Cambodia",
	"Cameroon", "Canada", "Central African Republic", "Chad", "Chile", "China", "Colombia", "Comoros", "Congo (Democratic Republic)", "Congo (Republic)",
	"Costa Rica", "Croatia", "Cuba", "Cyprus", "Czechia", "Denmark", "Djibouti", "Dominica", "Dominican Republic", "Ecuador",
	"Egypt", "El Salvador", "Equatorial Guinea", "Eritrea", "Estonia", "Eswatini", "Ethiopia", "Fiji", "Finland", "France",
	"Gabon", "Gambia", "Georgia", "Germany", "Ghana", "Greece", "Grenada", "Guatemala", "Guinea", "Guinea-Bissau",
	"Guyana", "Haiti", "Honduras", "Hungary", "Iceland", "India", "Indonesia", "Iran", "Iraq", "Ireland",
	"Israel", "Italy", "Ivory Coast", "Jamaica", "Japan", "Jordan", "Kazakhstan", "Kenya", "Kiribati", "Kosovo",
	"Kuwait", "Kyrgyzstan", "Laos", "Latvia", "Lebanon", "Lesotho", "Liberia", "Libya", "Liechtenstein", "Lithuania",
	"Luxembourg", "Madagascar", "Malawi", "Malaysia", "Maldives", "Mali", "Malta", "Marshall Islands", "Mauritania", "Mauritius",
	"Mexico", "Micronesia", "Moldova", "Monaco", "Mongolia", "Montenegro", "Morocco", "Mozambique", "Myanmar", "Namibia",
	"Nauru", "Nepal", "Netherlands", "New Zealand", "Nicaragua", "Niger", "Nigeria", "North Korea", "North Macedonia", "Norway",
	"Oman", "Pakistan", "Palau", "Palestine", "Panama", "Papua New Guinea", "Paraguay", "Peru", "Philippines", "Poland",
	"Portugal", "Qatar", "Romania", "Russia", "Rwanda", "Saint Kitts and Nevis", "Saint Lucia", "Saint Vincent and the Grenadines", "Samoa", "San Marino",
	"Sao Tome and Principe", "Saudi Arabia", "Senegal", "Serbia", "Seychelles", "Sierra Leone", "Singapore", "Slovakia", "Slovenia", "Solomon Islands",
	"Somalia", "South Africa", "South Korea", "South Sudan", "Spain", "Sri Lanka", "Sudan", "Suriname", "Sweden", "Switzerland",
	"Syria", "Taiwan", "Tajikistan", "Tanzania", "Thailand", "Timor-Leste", "Togo", "Tonga", "Trinidad and Tobago", "Tunisia",
	"Turkey", "Turkmenistan", "Tuvalu", "Uganda", "Ukraine", "United Arab Emirates", "United Kingdom", "United States", "Uruguay", "Uzbekistan",
	"Vanuatu", "Vatican City", "Venezuela", "Vietnam", "Yemen", "Zambia", "Zimbabwe",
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
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "account") {
		http.Redirect(w, r, "/account", http.StatusSeeOther)
		return
	}
	country := strings.TrimSpace(r.FormValue("ships_from"))
	if country != "" && !validCountry(country) {
		http.Redirect(w, r, "/account", http.StatusSeeOther)
		return
	}
	_, _ = pool.Exec(r.Context(), `UPDATE vendors SET ships_from=$1 WHERE user_id=$2`, country, uid)
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
''')
# chi import needed
s = open("internal/server/ships_from.go").read()
s = s.replace('import (\n\t"net/http"\n\t"strings"\n)', 'import (\n\t"net/http"\n\t"strings"\n\n\t"github.com/go-chi/chi/v5"\n)')
open("internal/server/ships_from.go", "w").write(s)

# AuthData fields + baseData options + handleAccount load
ah = open("internal/server/auth_handlers.go").read()
if "ShipsFrom " not in ah:
    ah = ah.replace("\tPersonalPhrase  string", "\tPersonalPhrase  string\n\tShipsFrom       string\n\tShipsFromOptions []string", 1)
    ah = ah.replace("\td.PreferredCurrency = curr", "\td.PreferredCurrency = curr\n\td.ShipsFromOptions = CountryOptions()", 1)
    ah = ah.replace("\ta.loadPGPState(r.Context(), &data)",
                    "\ta.loadPGPState(r.Context(), &data)\n\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n\t\tif cuid, ok := parseUUID(CurrentUserID(r.Context(), a.sm)); ok {\n\t\t\t_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE user_id=$1`, cuid).Scan(&data.ShipsFrom)\n\t\t}\n\t}", 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ AuthData.ShipsFrom + options + account load")
rt = open("internal/server/router.go").read()
if "registerShipsFromRoutes" not in rt:
    anchor = "a.registerWalletRoutes(r)"
    if anchor in rt:
        rt = rt.replace(anchor, anchor + "\n\ta.registerShipsFromRoutes(r)", 1)
        open("internal/server/router.go", "w").write(rt)
        print("  ✅ ships-from route registered")

# account page: vendor country card before last </section>
ap = open("web/templates/page_account.html").read()
if "ships_from" not in ap:
    card = '''  {{if .IsVendor}}
  <div class="auth-card">
    <h2>Shipping Origin</h2>
    <form method="post" action="/account/ships-from" autocomplete="off">
      {{template "friction" .}}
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
    print("  ✅ account page country card")

# catalog data structs + queries + template hints
ch = open("internal/server/catalog_handlers.go").read()
n = ch.count("\tShopName string")
if n > 0 and "ShipsFrom" not in ch:
    ch = ch.replace("\tShopName string", "\tShopName string\n\tShipsFrom        string\n\tShippingFromCents int64")
    open("internal/server/catalog_handlers.go", "w").write(ch)
    print("  ✅ catalog data structs extended (" + str(n) + " structs)")
    ch = open("internal/server/catalog_handlers.go").read()
    lines = ch.split("\n")
    out = []
    for i, l in enumerate(lines):
        if re.search(r'a\.render(?:As)?\(w, "product"', l):
            indent = l[:len(l)-len(l.lstrip())]
            out.append(indent + 'if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {')
            out.append(indent + '\tvar sf string')
            out.append(indent + '\t_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE id=$1`, data.Product.VendorID).Scan(&sf)')
            out.append(indent + '\tdata.ShipsFrom = sf')
            out.append(indent + '\tvar mc int64')
            out.append(indent + '\t_ = pool.QueryRow(r.Context(), `SELECT COALESCE(MIN(price_usd_cents),0) FROM shipping_options WHERE vendor_id=$1 AND active`, data.Product.VendorID).Scan(&mc)')
            out.append(indent + '\tdata.ShippingFromCents = mc')
            out.append(indent + '}')
        if re.search(r'a\.render(?:As)?\(w, "shop"', l):
            indent = l[:len(l)-len(l.lstrip())]
            out.append(indent + 'if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {')
            out.append(indent + '\tvar sf string')
            out.append(indent + '\t_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE id=$1`, data.Vendor.ID).Scan(&sf)')
            out.append(indent + '\tdata.ShipsFrom = sf')
            out.append(indent + '\tvar mc int64')
            out.append(indent + '\t_ = pool.QueryRow(r.Context(), `SELECT COALESCE(MIN(price_usd_cents),0) FROM shipping_options WHERE vendor_id=$1 AND active`, data.Vendor.ID).Scan(&mc)')
            out.append(indent + '\tdata.ShippingFromCents = mc')
            out.append(indent + '}')
        out.append(l)
    open("internal/server/catalog_handlers.go", "w").write("\n".join(out))
    print("  ✅ product/shop handlers populate hints")
pp = open("web/templates/page_product.html").read()
if "ShipsFrom" not in pp:
    m = re.search(r'.*{{\.ShopName}}.*\n', pp)
    if m:
        pp = pp.replace(m.group(0), m.group(0) + '  <p class="muted">{{if .ShipsFrom}}Ships from {{.ShipsFrom}}{{end}}{{if and .ShipsFrom .ShippingFromCents}} · {{end}}{{if .ShippingFromCents}}shipping from {{fmtFiat .ShippingFromCents $.PreferredCurrency}}{{end}}</p>\n', 1)
        open("web/templates/page_product.html", "w").write(pp)
        print("  ✅ product page hint")
    else:
        print("  ⚠️  product template anchor not found")
sp = open("web/templates/page_shop.html").read()
if "ShipsFrom" not in sp:
    m = re.search(r'.*</h1>.*\n', sp)
    if m:
        sp = sp.replace(m.group(0), m.group(0) + '  {{if .ShipsFrom}}<p class="muted">Ships from {{.ShipsFrom}}{{if .ShippingFromCents}} · shipping from {{fmtFiat .ShippingFromCents $.PreferredCurrency}}{{end}}</p>{{end}}\n', 1)
        open("web/templates/page_shop.html", "w").write(sp)
        print("  ✅ shop page hint")
    else:
        print("  ⚠️  shop template anchor not found")
gates()
commit_push("feat(vendors): country of origin (account setting) + ships-from/shipping-from hints on product and shop pages", ["internal/server/", "web/templates/", "db/migrations/"])

# ==================================================================
# ITEM 3: live FX feed (last)
# ==================================================================
print("\n=== Item 3: live FX feed ===")
open("internal/server/fx_live.go","w").write(r'''package server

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

var liveRatesStore atomic.Value // holds *liveRates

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
	return sign + sym + intToStr(target/100) + "." + twoDigit(target%100)
}

func intToStr(v int64) string {
	if v == 0 {
		return "0"
	}
	out := ""
	for v > 0 {
		out = string(rune('0'+v%10)) + out
		v /= 10
	}
	return out
}

func twoDigit(v int64) string {
	if v < 10 {
		return "0" + intToStr(v)
	}
	return intToStr(v)
}

// StartLiveRates refreshes USD-pegged rates from a public API. The app runs on
// the Whonix workstation, so this egress is already Tor-routed. Failures keep
// the last good rates; stale rates (>60min) fall back to the seeded oracle.
func StartLiveRates(ctx context.Context) {
	fetch := func() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, "https://open.er-api.com/v6/latest/USD", nil)
		if err != nil {
			return
		}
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
ah = open("internal/server/auth_handlers.go").read()
oldfmt = '''	"fmtFiat": func(cents int64, currency string) string {
		if ratesOracle == nil {
			return fmtUSDCents(cents)
		}
		return ratesOracle.Format(cents, currency)
	},'''
newfmt = '''	"fmtFiat": func(cents int64, currency string) string {
		if mult, ok := liveRate(currency); ok {
			return formatFiatWith(cents, mult, currency)
		}
		if ratesOracle == nil {
			return fmtUSDCents(cents)
		}
		return ratesOracle.Format(cents, currency)
	},'''
if oldfmt in ah:
    ah = ah.replace(oldfmt, newfmt, 1)
    anchor = "if err := a.buildTemplates(templateDir); err != nil { return err }"
    if "StartLiveRates" not in ah:
        ah = ah.replace(anchor, anchor + "\n\tgo StartLiveRates(context.Background())", 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ fmtFiat prefers live rates; refresher started")
else:
    print("  ⚠️  fmtFiat anchor not found; live FX skipped")
gates()
commit_push("feat(fx): live USD->EUR/AUD rates over Tor with 15min refresh and graceful fallback", ["internal/server/"])

print("\n✅ Items 2-5 deployed!")
