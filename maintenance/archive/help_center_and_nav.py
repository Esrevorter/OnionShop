#!/usr/bin/env python3
import subprocess, sys, os, base64, re, glob
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)

# ───────────────────────── 1) HELP HANDLERS ─────────────────────────
open("internal/server/help_handlers.go","w").write('''package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// registerHelpRoutes mounts the public Help Center. The operator guide is
// role-gated: operational detail is not public documentation.
func (a *App) registerHelpRoutes(r chi.Router) {
	r.Get("/help", a.handleHelpIndex)
	r.Get("/help/buyers", a.handleHelpBuyers)
	r.Get("/help/vendors", a.handleHelpVendors)
	adminOnly := a.RequireRole("admin")
	r.Method(http.MethodGet, "/help/admins", adminOnly(http.HandlerFunc(a.handleHelpAdmins)))
}

func (a *App) handleHelpIndex(w http.ResponseWriter, r *http.Request) {
	a.renderAs(w, "help", http.StatusOK, a.baseData(r))
}
func (a *App) handleHelpBuyers(w http.ResponseWriter, r *http.Request) {
	a.renderAs(w, "help_buyers", http.StatusOK, a.baseData(r))
}
func (a *App) handleHelpVendors(w http.ResponseWriter, r *http.Request) {
	a.renderAs(w, "help_vendors", http.StatusOK, a.baseData(r))
}
func (a *App) handleHelpAdmins(w http.ResponseWriter, r *http.Request) {
	a.renderAs(w, "help_admins", http.StatusOK, a.baseData(r))
}
''')
plog("✅ help_handlers.go")

# ───────────────────────── 2) HELP TEMPLATES ─────────────────────────
open("web/templates/page_help.html","w").write('''{{template "layout" .}}
{{define "title"}}Help Center · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Help Center</h1>
    <a href="/" class="btn-secondary">← Marketplace</a>
  </div>
  <p class="lede">How this marketplace works, end to end. Pick the guide that matches what you are doing.</p>

  <div class="help-grid">
    <a class="auth-card help-card" href="/help/buyers">
      <h2>Buying</h2>
      <p class="muted">Browse → cart → checkout → pay in XMR → escrow → confirm receipt or dispute → review.</p>
      <span class="badge badge-success">Buyer guide</span>
    </a>
    <a class="auth-card help-card" href="/help/vendors">
      <h2>Selling</h2>
      <p class="muted">Apply → pay the registration fee → approval → PGP key → shipping → listings → ship → get paid.</p>
      <span class="badge badge-success">Vendor guide</span>
    </a>
    {{if .IsAdmin}}
    <a class="auth-card help-card" href="/help/admins">
      <h2>Operating</h2>
      <p class="muted">Approvals, fees, disputes, withdrawals, automated timers, and OpSec rules.</p>
      <span class="badge badge-muted">Admin guide</span>
    </a>
    {{end}}
  </div>

  <div class="auth-card" style="margin-top:1.5rem;">
    <h2>The short version</h2>
    <ol class="help-steps">
      <li><strong>Prices are shown in your currency</strong> (USD / EUR / AUD), but <strong>payment is always in Monero (XMR)</strong>.</li>
      <li><strong>Funds are held in escrow</strong> until you confirm receipt, or the inspection window ends.</li>
      <li><strong>Every order has its own payment address</strong> and an exact amount. Never reuse an old address.</li>
      <li><strong>Delivery details are encrypted</strong> to the vendor's PGP key. The site cannot read them.</li>
      <li><strong>Everything is in-app</strong>: order updates arrive in <a href="/messages">Messages</a>. No email, no tracking scripts.</li>
    </ol>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>Order statuses at a glance</h2>
    <table class="data-table">
      <thead><tr><th>Status</th><th>Meaning</th><th>What happens next</th></tr></thead>
      <tbody>
        <tr><td><span class="badge badge-muted">awaiting_payment</span></td><td>Order created, not yet paid</td><td>Pay the exact amount within 12 hours, or it is cancelled</td></tr>
        <tr><td><span class="badge badge-success">in_escrow</span></td><td>Payment confirmed, funds held</td><td>Vendor ships; buyer may cancel for a refund before shipment</td></tr>
        <tr><td><span class="badge badge-success">shipped</span></td><td>Vendor marked it sent</td><td>Buyer confirms receipt (release) or opens a dispute</td></tr>
        <tr><td><span class="badge badge-muted">disputed</span></td><td>A moderator is reviewing</td><td>Resolution releases to vendor or refunds the buyer</td></tr>
        <tr><td><span class="badge badge-success">released</span></td><td>Completed</td><td>Funds credited to the vendor; buyer can leave a review</td></tr>
        <tr><td><span class="badge badge-muted">refunded</span></td><td>Money returned</td><td>Sent on-chain to the buyer's refund address</td></tr>
        <tr><td><span class="badge badge-muted">cancelled</span></td><td>Unpaid / expired</td><td>Nothing was charged</td></tr>
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')

open("web/templates/page_help_buyers.html","w").write('''{{template "layout" .}}
{{define "title"}}Buyer Guide · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Buyer Guide</h1>
    <a href="/help" class="btn-secondary">← Help Center</a>
  </div>

  <div class="auth-card">
    <h2>1 · Account &amp; safety</h2>
    <ol class="help-steps">
      <li>Register with a username and a <strong>long password</strong> (10+ characters). A CAPTCHA keeps bots out.</li>
      <li>Set your <strong>anti-phishing phrase</strong> in <a href="/account">Account</a>. It appears in the header on every page — if it is missing or wrong, you are not on the real site.</li>
      <li>Optional but recommended: enable <strong>two-factor authentication (TOTP)</strong> and save your backup codes.</li>
      <li>Always verify the <code>.onion</code> address before signing in.</li>
    </ol>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>2 · Finding things</h2>
    <p>Browse the <a href="/">Marketplace</a>, use <a href="/search">Search</a>, or open a vendor's shop. Prices display in your chosen currency — switch with the <strong>USD / EUR / AUD</strong> pills. Settlement is always in XMR.</p>
    <p class="muted">Listings show real dispatch history when available ("2d dispatch"), not just the vendor's claim.</p>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>3 · Checkout</h2>
    <ol class="help-steps">
      <li>Add items to your <a href="/cart">Cart</a>. Items are grouped per vendor.</li>
      <li>At checkout, <strong>choose a shipping method for each vendor</strong>.</li>
      <li>Enter your <strong>delivery address / instructions</strong>. These are encrypted to the vendor's PGP public key — the server stores only ciphertext and never decrypts it.</li>
      <li>Enter a <strong>refund XMR address</strong>. If anything goes wrong before shipment, your money returns here automatically.</li>
      <li>Solve the CAPTCHA and place the order. One checkout with several vendors becomes <strong>one order per vendor</strong>, each with its own payment address.</li>
    </ol>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>4 · Paying</h2>
    <ol class="help-steps">
      <li>Open the order and press <strong>Pay</strong>. Click the address block to select it, then copy.</li>
      <li>Send <strong>exactly</strong> the shown XMR amount to that address. Amounts are rounded to 6 decimals so what you see is what you send.</li>
      <li>Payment is detected automatically after the required confirmations — usually within a minute or two of the network confirming.</li>
      <li><strong>Underpaid?</strong> Send the remainder to the same address. <strong>Overpaid?</strong> The order is held for manual review — do not send more.</li>
      <li>Unpaid orders expire after <strong>12 hours</strong>. Nothing is charged.</li>
    </ol>
    <div class="notice" style="margin-top:.75rem;"><strong>Never reuse an address.</strong> Each order has a unique subaddress; sending to an old one cannot be matched to a new order.</div>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>5 · After payment</h2>
    <ul class="help-list">
      <li><strong>in_escrow</strong> — funds are held. The vendor is asked to ship. You can still <strong>Cancel &amp; refund</strong> at this stage.</li>
      <li><strong>shipped</strong> — inspect the goods. Press <strong>Release Payment</strong> when satisfied, or <strong>Extend escrow once (+7 days)</strong> if you need more time.</li>
      <li><strong>Auto-release</strong> — if you do nothing, funds release after the shipping estimate plus a 3-day grace period.</li>
      <li><strong>Problem?</strong> Open a <a href="/disputes">dispute</a> from the order. A moderator resolves it: release to vendor, or refund to your refund address.</li>
      <li>If a vendor never ships, an automatic refund is issued after 3 days in escrow.</li>
    </ul>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>6 · Messages, reviews, support</h2>
    <ul class="help-list">
      <li>Every order event lands in <a href="/messages">Messages</a>. The header link turns <strong style="color:#ff5c5c;">red</strong> while you have unread messages.</li>
      <li>You can hide a conversation from your inbox, restore it, or delete your own messages.</li>
      <li>Leave a <strong>review</strong> once an order is shipped or released (within the review window).</li>
      <li>Account or platform problems: open a <a href="/tickets">support ticket</a>.</li>
    </ul>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>FAQ</h2>
    <details><summary>Why Monero and not Bitcoin?</summary><p class="muted">Bitcoin payments are permanently linkable on a public ledger. Monero keeps your purchases private. This shop never asks for your real identity.</p></details>
    <details><summary>Can the site read my delivery address?</summary><p class="muted">No. It is encrypted to the vendor's public key before storage. Only the vendor's private key can decrypt it, offline.</p></details>
    <details><summary>Where do refunds go?</summary><p class="muted">On-chain, to the refund address you supplied at checkout.</p></details>
    <details><summary>Why no JavaScript?</summary><p class="muted">Scripts are disabled by policy for safety. Everything works with plain forms and links, including copy-to-select address blocks.</p></details>
  </div>
</section>
{{end}}
''')

open("web/templates/page_help_vendors.html","w").write('''{{template "layout" .}}
{{define "title"}}Vendor Guide · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Vendor Guide</h1>
    <a href="/help" class="btn-secondary">← Help Center</a>
  </div>

  <div class="auth-card">
    <h2>1 · Becoming a vendor</h2>
    <ol class="help-steps">
      <li>Apply from <a href="/vendor/apply">Apply to become a vendor</a> with your shop name.</li>
      <li>Pay the <strong>registration fee</strong> at <a href="/vendor/fee">Vendor Fee</a> (amount set by the operator, entered in USD, paid in XMR). A unique address is generated; payment is detected automatically.</li>
      <li>An administrator then <strong>approves</strong> your shop. Both steps are required: paying alone does not activate the shop, and approval alone does not unlock selling until the fee is settled.</li>
    </ol>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>2 · Required setup before you can sell</h2>
    <ul class="help-list">
      <li><strong>PGP public key</strong> — upload it in <a href="/account">Account</a>. Buyer delivery details are encrypted to this key. <em>Without a key, buyers cannot check out with your items.</em> Keep the private key offline; the server never sees it. See the <a href="/pgp">PGP tool</a>.</li>
      <li><strong>Shipping options</strong> — define at least one active option in <a href="/vendor/shipping">Shipping</a> (title, price, delivery estimate in days). Listings cannot be created without it, and the estimate drives the buyer's auto-release deadline.</li>
      <li><strong>Ships-from</strong> — set your dispatch region in Account so buyers see it.</li>
    </ul>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>3 · Listings</h2>
    <ol class="help-steps">
      <li>Create listings in <a href="/vendor/products">My Listings</a>: title, description, <strong>price in USD</strong>, stock, category, images.</li>
      <li>Images are re-encoded and stripped of metadata (EXIF/GPS) automatically.</li>
      <li>Listings start as <strong>draft</strong>; press <strong>Publish</strong> to make them visible. Remove them any time.</li>
      <li>Stock is decremented atomically at checkout — you cannot oversell.</li>
    </ol>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>4 · Handling orders</h2>
    <ol class="help-steps">
      <li>You are notified in <a href="/messages">Messages</a> <strong>only when an order is paid</strong> and in escrow.</li>
      <li>Open the order, copy the <strong>PGP-encrypted delivery block</strong>, and decrypt it offline with your private key.</li>
      <li>Ship, then press <strong>Mark as Shipped</strong> (add an optional note for the buyer). This starts the inspection window: shipping estimate + 3-day grace.</li>
      <li>The buyer confirms receipt, or funds auto-release when the window ends. Open disputes block auto-release until a moderator resolves them.</li>
      <li>If you do not ship within 3 days of payment, the order is auto-refunded to the buyer.</li>
    </ol>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>5 · Getting paid</h2>
    <ul class="help-list">
      <li><a href="/wallet">Wallet</a> shows your <strong>available balance</strong> (released orders) and <strong>pending</strong> (in escrow / shipped / disputed), plus ledger history.</li>
      <li>Request a withdrawal to your XMR address. Requests are reviewed by an administrator; when marked <strong>paid</strong>, the payout is broadcast on-chain and recorded against your balance.</li>
      <li>Balances come from the double-entry ledger, not from the chain — the ledger is the source of truth.</li>
    </ul>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>6 · Reputation</h2>
    <p><a href="/vendor/stats">Statistics</a> shows sales, customers, ratings and listing health. Buyers can review shipped/released orders; your real dispatch speed is computed from order history and shown publicly.</p>
    <div class="notice" style="margin-top:.75rem;"><strong>OpSec:</strong> never put personal details in listings or messages, never reuse a payout address across identities, and keep your private keys off this server.</div>
  </div>
</section>
{{end}}
''')

open("web/templates/page_help_admins.html","w").write('''{{template "layout" .}}
{{define "title"}}Operator Guide · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Operator Guide</h1>
    <a href="/help" class="btn-secondary">← Help Center</a>
  </div>

  <div class="auth-card">
    <h2>Daily operations</h2>
    <table class="data-table">
      <thead><tr><th>Task</th><th>Where</th><th>Notes</th></tr></thead>
      <tbody>
        <tr><td>Approve / reject vendors</td><td><a href="/admin/vendors">Vendors</a></td><td>Approval and fee settlement are both required before a shop can operate</td></tr>
        <tr><td>Set the registration fee</td><td><a href="/admin/settings">Settings</a></td><td>Entered in USD, converted to XMR at request time; 0 disables the fee</td></tr>
        <tr><td>Resolve disputes</td><td><a href="/admin/disputes">Disputes</a></td><td>Release credits the vendor; refund pays the buyer on-chain</td></tr>
        <tr><td>Review withdrawals</td><td><a href="/admin/withdrawals">Withdrawals</a></td><td><strong>paid</strong> broadcasts the transaction and debits the vendor ledger</td></tr>
        <tr><td>Support tickets</td><td><a href="/admin/tickets">Tickets</a></td><td>Escalate to a dispute when it concerns an order</td></tr>
        <tr><td>Users &amp; sessions</td><td><a href="/admin/users">Users</a></td><td>Ban/suspend, inspect sessions</td></tr>
        <tr><td>Audit trail</td><td><a href="/admin/audit">Audit</a></td><td>Administrative actions are append-only</td></tr>
      </tbody>
    </table>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>Automated timers (hourly cron)</h2>
    <ul class="help-list">
      <li><strong>12 h</strong> — unpaid orders are cancelled; the buyer is notified.</li>
      <li><strong>3 days in escrow without shipment</strong> — automatic refund to the buyer's refund address.</li>
      <li><strong>Shipped + estimate + 3-day grace</strong> — auto-release to the vendor, unless a dispute is open.</li>
    </ul>
    <p class="muted">Payment detection is polling only — never inbound webhooks. The hidden service is unreachable inbound by design.</p>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>Money invariants</h2>
    <ul class="help-list">
      <li>Escrow transitions go through the pure state machine; the database CHECK enforces the same graph.</li>
      <li>Ledger entries are double-entry, append-only, and idempotent (<code>release:&lt;order&gt;</code>, <code>refund:&lt;order&gt;</code>, <code>withdraw:&lt;id&gt;</code>). Replays are no-ops.</li>
      <li>Payments confirm on an <strong>exact amount</strong> to the order's own subaddress. Overpayment is flagged for manual review and never auto-releases; underpayment asks for the delta.</li>
      <li>Refunds and payouts are broadcast on-chain and recorded with their transaction hash.</li>
    </ul>
  </div>

  <div class="auth-card" style="margin-top:1rem;">
    <h2>OpSec rules that must not drift</h2>
    <ul class="help-list">
      <li>Hidden service terminates on the <strong>Whonix-Gateway</strong>; the app runs on the Workstation. Never Tor-over-Tor.</li>
      <li>With <code>NGINX_BIND_IP=0.0.0.0</code>, the host firewall <strong>must</strong> restrict 8080/8443 to the Gateway IP.</li>
      <li>No client IP logging, no email, no third-party assets, no JavaScript (<code>script-src 'none'</code>).</li>
      <li>Self-signed ECDSA P-384 certificate with the exact onion SAN. No CA-issued certs, no SPKI pins, never advise bypassing warnings.</li>
      <li>Only <strong>public</strong> PGP keys are stored; the server never decrypts anything.</li>
      <li>Backups are age-encrypted to an offline recipient; restore drills are part of readiness, not optional.</li>
    </ul>
  </div>
</section>
{{end}}
''')
plog("✅ 4 help templates")

# ───────────────────────── 3) GROUPED HEADER ─────────────────────────
# discover real admin GET routes so the menu never links to nothing
src_all = ""
for f in glob.glob("internal/server/*.go"):
    src_all += open(f).read()
admin_paths = sorted(set(re.findall(r'http\.MethodGet,\s*"(/admin[^"]*)"', src_all) + re.findall(r'r\.Get\("(/admin[^"]*)"', src_all)))
labels = {"/admin":"Dashboard","/admin/settings":"Settings","/admin/vendors":"Vendors","/admin/users":"Users",
          "/admin/orders":"Orders","/admin/disputes":"Disputes","/admin/tickets":"Tickets",
          "/admin/withdrawals":"Withdrawals","/admin/audit":"Audit log","/admin/categories":"Categories"}
admin_links = "\n".join(f'          <a href="{p}">{labels.get(p, p.replace("/admin/","").replace("_"," ").title())}</a>'
                        for p in admin_paths if "{" not in p)
plog(f"  admin menu entries: {len([p for p in admin_paths if '{' not in p])}")

lay = "web/templates/layout.html"
s = open(lay).read()

style = '''<style>
.site-nav details.nav-group{position:relative;display:inline-block;}
.site-nav details.nav-group>summary{list-style:none;cursor:pointer;padding:.35rem .65rem;border-radius:.55rem;white-space:nowrap;}
.site-nav details.nav-group>summary::-webkit-details-marker{display:none;}
.site-nav details.nav-group>summary::after{content:" \\25BE";opacity:.65;font-size:.8em;}
.site-nav details.nav-group[open]>summary{background:rgba(255,255,255,.08);}
.site-nav .nav-menu{position:absolute;right:0;top:calc(100% + .4rem);min-width:230px;background:var(--surface-raised,#121a18);border:1px solid var(--line,rgba(255,255,255,.14));border-radius:.75rem;padding:.4rem;display:flex;flex-direction:column;gap:.1rem;z-index:60;box-shadow:0 14px 34px rgba(0,0,0,.5);}
.site-nav .nav-menu a{padding:.5rem .65rem;border-radius:.5rem;text-decoration:none;color:inherit;font-size:.95rem;}
.site-nav .nav-menu a:hover{background:rgba(255,255,255,.08);}
.help-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(260px,1fr));gap:1rem;margin-top:1rem;}
.help-card{text-decoration:none;color:inherit;display:block;}
.help-card:hover{border-color:var(--accent,#8a5fc4);}
.help-steps{margin:.5rem 0 0;padding-left:1.2rem;line-height:1.75;}
.help-list{margin:.5rem 0 0;padding-left:1.1rem;line-height:1.8;}
details>summary{cursor:pointer;}
</style>
</head>'''
if ".nav-menu" not in s:
    s = s.replace("</head>", style, 1)

nav = '''<nav class="site-nav" aria-label="Main navigation">
      <a href="/">Marketplace</a>
      <a href="/search">Search</a>
      {{if .IsAuthenticated}}
        <a href="/cart">Cart</a>
        <a href="/orders">Orders</a>
        <a href="/messages"{{if .MessagesUnread}} style="color:#ff5c5c;font-weight:700;"{{end}}>Messages{{if .MessagesUnread}} ({{.MessagesUnread}}){{end}}</a>
        {{if or .IsAdmin .IsVendor}}
        <details class="nav-group">
          <summary>Selling</summary>
          <div class="nav-menu">
            <a href="/vendor/products">My Listings</a>
            <a href="/vendor/shipping">Shipping Options</a>
            <a href="/vendor/fee">Registration Fee</a>
            <a href="/vendor/stats">Statistics</a>
            <a href="/wallet">Wallet &amp; Payouts</a>
            <a href="/help/vendors">Vendor Guide</a>
          </div>
        </details>
        {{end}}
        {{if .IsAdmin}}
        <details class="nav-group">
          <summary>Admin</summary>
          <div class="nav-menu">
''' + admin_links + '''
            <a href="/help/admins">Operator Guide</a>
          </div>
        </details>
        {{end}}
        <details class="nav-group">
          <summary>Account</summary>
          <div class="nav-menu">
            {{if .PersonalPhrase}}<span class="phrase-badge" title="Your anti-phishing phrase">✓ {{.PersonalPhrase}}</span>{{end}}
            <a href="/account">Settings &amp; Security</a>
            {{if not (or .IsAdmin .IsVendor)}}<a href="/wallet">Wallet</a>{{end}}
            <a href="/disputes">Disputes</a>
            <a href="/tickets">Support Tickets</a>
            <a href="/pgp">PGP Tool</a>
            <a href="/help">Help Center</a>
          </div>
        </details>
      {{else}}
        <a href="/help">Help</a>
        <a href="/login">Log in</a>
        <a class="button" href="/register">Create account</a>
      {{end}}
    </nav>'''
s2 = re.sub(r'<nav class="site-nav".*?</nav>', nav, s, count=1, flags=re.S)
if s2 == s:
    plog("❌ nav block not found"); sys.exit(1)
s = s2
# session bar: drop duplicate Messages link (now in primary nav)
s = re.sub(r'<a href="/messages"[^>]*>Messages[^<]*(\{\{[^}]*\}\}[^<]*)*</a>\s*', '', s, count=1)
# footer: add help link
if '/help' not in s.split('<footer')[-1]:
    s = s.replace('<div class="footer-inner">', '<div class="footer-inner"><a href="/help" style="color:inherit;">Help</a> · ', 1)
open(lay,"w").write(s)
plog("✅ grouped header + help links")

# ───────────────────────── 4) register help routes ─────────────────────────
p="internal/server/auth_handlers.go"; s=open(p).read()
if "registerHelpRoutes" not in s:
    for anchor in ["\ta.registerCatalogRoutes(r)\n", "\ta.registerVendorRoutes(r)\n"]:
        if anchor in s:
            s=s.replace(anchor, anchor+"\ta.registerHelpRoutes(r)\n",1); open(p,"w").write(s); plog("✅ help routes registered"); break
    else:
        plog("❌ no registration anchor"); sys.exit(1)

# ───────────────────────── 5) TEMPLATE AUDIT → file ─────────────────────────
R=["════════ UI/UX TEMPLATE AUDIT ════════"]
for f in sorted(glob.glob("web/templates/*.html")):
    t=open(f).read(); base=os.path.basename(f); issues=[]
    if base.startswith("page_") and not t.lstrip().startswith('{{template "layout" .}}'):
        issues.append("missing layout include at top")
    for m in re.finditer(r'<form[^>]*method="post"[^>]*>(.*?)</form>', t, re.S|re.I):
        if "csrf_token" not in m.group(1): issues.append("POST form without csrf_token")
        if 'class="button"' in m.group(1) and "btn-secondary" in m.group(1): pass
    if re.search(r'<a\b[^>]*>(?:(?!</a>).)*<form', t, re.S): issues.append("form nested inside <a> (invalid HTML)")
    for m in re.finditer(r'<img\b[^>]*>', t):
        if "alt=" not in m.group(0): issues.append("img without alt")
    if "<table" in t and "<thead" not in t: issues.append("table without thead")
    if "{{template \"friction\" .}}" in t: issues.append("uses friction partial (verify GET mints challenge)")
    if issues: R.append(f"\n{base}:\n  - " + "\n  - ".join(sorted(set(issues))))
open("ui_audit_report.txt","w").write("\n".join(R))
plog("\n"+"\n".join(R[:40]))
plog(f"\n📄 full report: ui_audit_report.txt ({os.path.getsize('ui_audit_report.txt')} bytes)")

# ───────────────────────── 6) gates + ship ─────────────────────────
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","internal/server","web/templates"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","feat(ux): Help Center (buyer/vendor/operator guides) + grouped no-JS header nav"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ /help, /help/buyers, /help/vendors, /help/admins live; header grouped (Selling / Admin / Account).")
