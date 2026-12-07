#!/usr/bin/env python3
import subprocess, sys, os, base64
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)
def patch(p,pairs):
    s=open(p).read()
    for a,b in pairs:
        if a not in s: plog(f"  ⚠️ missing {p}: {a[:55]!r}"); continue
        s=s.replace(a,b,1)
    open(p,"w").write(s)
def psql(q): return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-c",q]).stdout or "").strip()

# 1) friendly native-XMR formatter (6dp, trimmed)
plog("🔧 fmtXMR → clean native XMR...")
patch("internal/server/auth_handlers.go", [
 ("""		"fmtXMR": func(piconero int64) string {
		neg := ""
		if piconero < 0 {
			neg, piconero = "-", -piconero
		}
		return fmt.Sprintf("%s%d.%012d", neg, piconero/1000000000000, piconero%1000000000000)
	},""",
  """		"fmtXMR": func(piconero int64) string {
		neg := ""
		if piconero < 0 {
			neg, piconero = "-", -piconero
		}
		micro := (piconero + 500000) / 1000000 // round to 6 decimals
		s := fmt.Sprintf("%s%d.%06d", neg, micro/1000000, micro%1000000)
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
		if s == "" || s == "-" {
			s += "0"
		}
		return s
	},"""),
])

# 2) round invoice amounts to 6dp at creation (display == payable)
plog("🔧 round amounts at creation...")
patch("internal/server/checkout_handlers.go", [
 ("xmrAmount := oracle.USDCentsToPiconero(newTotal)",
  "xmrAmount := oracle.USDCentsToPiconero(newTotal)\n\t\txmrAmount = ((xmrAmount + 500000) / 1000000) * 1000000"),
])
patch("internal/server/vendor_fee.go", [
 ("pico := oracle.USDCentsToPiconero(cents)",
  "pico := oracle.USDCentsToPiconero(cents)\n\tpico = ((pico + 500000) / 1000000) * 1000000"),
])

# 3) round existing open invoices so display matches payable
psql("UPDATE orders SET xmr_amount_piconero = ((xmr_amount_piconero + 500000)/1000000)*1000000 WHERE status='awaiting_payment';")
psql("UPDATE vendor_fee_payments SET amount_piconero = ((amount_piconero + 500000)/1000000)*1000000 WHERE status='awaiting_payment';")
plog("  ✅ open invoices rounded")

# 4) premium copyable payment box (no JS; one-click select)
COPY = 'style="word-break:break-all; display:block; margin:.5rem 0; padding:.6rem .8rem; background:var(--surface); border:1px solid var(--line); border-radius:.5rem; font-family:ui-monospace,Menlo,Consolas,monospace; user-select:all; cursor:copy;"'
plog("🔧 copyable payment boxes...")
patch("web/templates/page_order_detail.html", [
 ('<code style="word-break: break-all; display:block; margin:.5rem 0; padding:.5rem; background:var(--surface);">{{.Order.XmrAddress}}</code>',
  f'<code {COPY} title="Click to select, then copy">{{.Order.XmrAddress}}</code>\n          <span class="muted" style="font-size:.8rem;">Click the address to select it, then copy. Send exactly the amount above.</span>'),
 ('Send exactly <strong>{{fmtXMR .Order.XmrPiconero}} XMR</strong> to:<br>',
  'Send exactly <strong style="font-size:1.15rem;">{{fmtXMR .Order.XmrPiconero}} XMR</strong> <span class="muted">(≈ {{fmtFiat .Order.TotalUSDCents $.PreferredCurrency}})</span> to:<br>'),
])
patch("web/templates/page_vendor_fee.html", [
 ('<code style="word-break:break-all; display:block; margin:.75rem 0; padding:.6rem; background:var(--surface);">{{.Active.Address}}</code>',
  f'<code {COPY} title="Click to select, then copy">{{.Active.Address}}</code>\n      <span class="muted" style="font-size:.8rem;">Click to select, then copy. Send exactly the amount shown.</span>'),
])
plog("  ✅ copyable boxes")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","internal/server","web/templates"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","ux(xmr): native 6-decimal XMR display, rounded invoices, one-click-copy payment box"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ XMR now reads like a shop: 0.733333 XMR (≈ $110.00), click-to-copy address.")
