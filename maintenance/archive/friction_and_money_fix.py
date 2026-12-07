#!/usr/bin/env python3
import subprocess, sys, os, base64, re, glob, collections
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)

SRC={f:open(f).read() for f in glob.glob("internal/server/*.go") if not f.endswith("_test.go")}
def funcs(text):
    out=[]
    for m in re.finditer(r'func\s+(?:\([^)]*\)\s*)?(\w+)\s*\([^)]*\)[^{]*\{', text):
        i=text.index("{",m.start()); d=0; j=i
        while j<len(text):
            if text[j]=="{": d+=1
            elif text[j]=="}":
                d-=1
                if d==0: break
            j+=1
        out.append((m.group(1), m.start(), j+1, text[m.start():j+1]))
    return out
FN={}   # name -> (file, body)
for f,t in SRC.items():
    for n,s,e,b in funcs(t): FN[n]=(f,b)

# route table: (method, path) -> handler
routes=[]
for f,t in SRC.items():
    for m in re.finditer(r'r\.Method\(http\.Method(Get|Post),\s*"([^"]+)"[^\n]*?a\.(\w+)\)', t):
        routes.append((m.group(1).upper(), m.group(2), m.group(3)))
    for m in re.finditer(r'r\.(Get|Post)\(\s*"([^"]+)"\s*,\s*a\.(\w+)\)', t):
        routes.append((m.group(1).upper(), m.group(2), m.group(3)))
def match_route(action):
    norm=re.sub(r'\{\{[^}]*\}\}','*',action)
    for meth,path,h in routes:
        if meth!="POST": continue
        rx="^"+re.escape(path).replace(r"\{id\}","[^/]+").replace(r"\{mid\}","[^/]+")+"$"
        rx=re.sub(r"\\\{[^}]+\\\}","[^/]+",rx)
        if re.match(rx, norm.replace("*","X")) or re.match(rx, norm): return h
    return None

plog("──── friction: route-precise decision ────")
patched=0
for tf in sorted(glob.glob("web/templates/page_*.html")):
    t=open(tf).read()
    if '{{template "friction"' not in t: continue
    name=os.path.basename(tf)[5:-5]
    actions=[ (re.search(r'action\s*=\s*"([^"]*)"',m.group(1)) or [None,""])[1]
              for m in re.finditer(r'<form\b([^>]*)>(.*?)</form>', t, re.S|re.I)
              if re.search(r'method\s*=\s*["\']?post', m.group(1), re.I) ]
    purposes=set(); gated=False
    for a in actions:
        h=match_route(a)
        if h and h in FN and "requireFriction" in FN[h][1]:
            gated=True
            pm=re.search(r'requireFriction\(w,\s*r,\s*"([^"]+)"\)', FN[h][1])
            if pm: purposes.add(pm.group(1))
    if not gated:
        plog(f"  skip {name}: POSTs are CSRF+honeypot only (no friction gate) — correct by policy")
        continue
    purpose=sorted(purposes)[0] if purposes else "account"
    for f,txt in list(SRC.items()):
        changed=False
        for n,s,e,b in funcs(txt):
            if not re.search(r'a\.render\w*\(w,\s*"'+re.escape(name)+r'"', b): continue
            if "newChallenge" in b: continue
            rm=re.search(r'a\.render\w*\(w,\s*"'+re.escape(name)+r'",\s*[^,]+,\s*(\w+)\)', b)
            if not rm: continue
            var=rm.group(1)
            mint=f'\tif {var}.Captcha = a.newChallenge(w, r, "{purpose}"); {var}.Captcha == nil {{ return }}\n\t'
            nb=b[:rm.start()]+mint+b[rm.start():]
            txt=txt[:s]+nb+txt[e:]; changed=True; patched+=1
            plog(f"  FIX  {name} ← {n}(): mint '{purpose}' before render")
            break
        if changed:
            open(f,"w").write(txt); SRC[f]=txt
plog(f"renderers patched: {patched}")

# ── exact decimal money parsing (no float in money path) ──
open("internal/server/money_parse.go","w").write('''package server

import (
	"fmt"
	"strings"
)

// parseDecimalUnits converts a human decimal string to integer minor units
// EXACTLY (no float anywhere in the money path — TASKS.md §10.4).
// decimals=2 for USD cents, 12 for piconero. Rejects overflow and junk.
func parseDecimalUnits(s string, decimals int) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" { return 0, fmt.Errorf("empty amount") }
	if strings.HasPrefix(s, "-") { return 0, fmt.Errorf("negative amount") }
	whole, frac := s, ""
	if i := strings.IndexAny(s, ".,"); i >= 0 {
		whole, frac = s[:i], s[i+1:]
		if strings.ContainsAny(frac, ".,") { return 0, fmt.Errorf("malformed amount") }
	}
	if whole == "" { whole = "0" }
	for _, c := range whole + frac {
		if c < '0' || c > '9' { return 0, fmt.Errorf("malformed amount") }
	}
	if len(frac) > decimals { return 0, fmt.Errorf("too many decimal places (max %d)", decimals) }
	frac = frac + strings.Repeat("0", decimals-len(frac))
	var scale int64 = 1
	for i := 0; i < decimals; i++ { scale *= 10 }
	var w int64
	for _, c := range whole {
		d := int64(c - '0')
		if w > (9223372036854775807-d)/10 { return 0, fmt.Errorf("amount too large") }
		w = w*10 + d
	}
	if w > 9223372036854775807/scale { return 0, fmt.Errorf("amount too large") }
	var fr int64
	for _, c := range frac { fr = fr*10 + int64(c-'0') }
	total := w*scale + fr
	if total <= 0 { return 0, fmt.Errorf("amount must be positive") }
	return total, nil
}
''')
open("internal/server/money_parse_test.go","w").write('''package server

import "testing"

func TestParseDecimalUnits(t *testing.T) {
	cases := []struct{ in string; d int; want int64; bad bool }{
		{"0.733333", 12, 733333000000, false},
		{"1", 12, 1000000000000, false},
		{"110.00", 2, 11000, false},
		{"0,01", 2, 1, false},
		{"0.000000000001", 12, 1, false},
		{"0.0000000000001", 12, 0, true},
		{"-1", 2, 0, true},
		{"abc", 2, 0, true},
		{"0", 2, 0, true},
		{"99999999999999999999", 12, 0, true},
	}
	for _, c := range cases {
		got, err := parseDecimalUnits(c.in, c.d)
		if c.bad { if err == nil { t.Fatalf("%q: expected error, got %d", c.in, got) }; continue }
		if err != nil || got != c.want { t.Fatalf("%q: got %d err %v want %d", c.in, got, err, c.want) }
	}
}
''')
plog("✅ exact decimal parser + test")

# ── wallet: shared ledger-backed render + friction + exact amount ──
p="internal/server/wallet_ledger.go"; s=open(p).read()
if "func (a *App) renderWalletPage(" not in s:
    s=s.replace("func (a *App) handleWalletPage(w http.ResponseWriter, r *http.Request) {",
"""func (a *App) handleWalletPage(w http.ResponseWriter, r *http.Request) {
	a.renderWalletPage(w, r, http.StatusOK, "", "")
}

// renderWalletPage is the single wallet renderer: ledger balance + history +
// a freshly minted challenge, so every POST re-render stays complete.
func (a *App) renderWalletPage(w http.ResponseWriter, r *http.Request, code int, errMsg, flash string) {""",1)
    s=s.replace("""	if data.Captcha = a.newChallenge(w, r, "withdraw"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "wallet", http.StatusOK, data)""",
"""	data.Error, data.Flash = errMsg, flash
	if data.Captcha = a.newChallenge(w, r, "withdraw"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "wallet", code, data)""",1)
    open(p,"w").write(s); plog("✅ wallet: shared renderer")

p="internal/server/withdrawal_handlers.go"; s=open(p).read()
m=re.search(r'func \(a \*App\) handleWithdrawSubmit\(w http.ResponseWriter, r \*http\.Request\) \{', s)
if m:
    i=s.index("{",m.start()); d=0; j=i
    while j<len(s):
        if s[j]=="{": d+=1
        elif s[j]=="}":
            d-=1
            if d==0: break
        j+=1
    new='''func (a *App) handleWithdrawSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil { writeGenericError(w); return }
	fail := func(msg string) { a.renderWalletPage(w, r, http.StatusUnprocessableEntity, msg, "") }
	if honeypotTriggered(r) || !a.requireFriction(w, r, "withdraw") {
		fail("Human verification failed, please try again.")
		return
	}
	if a.auth == nil { fail("service unavailable"); return }
	v, err := a.auth.VendorGetByUser(ctx, *uid)
	if err != nil || v == nil || !v.Approved { fail("only approved vendors can request withdrawals"); return }
	amountPiconero, err := parseDecimalUnits(r.FormValue("amount_piconero"), 12)
	if err != nil { fail("invalid withdrawal amount: " + err.Error()); return }
	xmrAddress := strings.TrimSpace(r.FormValue("xmr_address"))
	if xmrAddress == "" { fail("monero address is required"); return }
	ws, ok := a.vendor.(WithdrawalStore)
	if !ok { fail("withdrawal service unavailable"); return }
	if err := ws.CreateWithdrawalRequest(ctx, v.ID, amountPiconero, xmrAddress); err != nil {
		fail("could not create withdrawal request: " + err.Error())
		return
	}
	a.renderWalletPage(w, r, http.StatusOK, "", "Withdrawal request submitted (subject to review).")
}'''
    s=s[:m.start()]+new+s[j+1:]
    if '"strconv"' in s and "strconv." not in s: s=s.replace('\t"strconv"\n','')
    open(p,"w").write(s); plog("✅ withdraw: friction + exact amount + full wallet re-render")

# ── product price & vendor fee: exact cents ──
p="internal/server/product_handlers.go"; s=open(p).read()
s=s.replace("""	priceUSD, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("price_usd")), 64)
	if err != nil || priceUSD <= 0 {
		return nil, "price must be a positive USD amount"
	}
	priceCents := int64(priceUSD * 100)""",
"""	priceCents, err := parseDecimalUnits(r.FormValue("price_usd"), 2)
	if err != nil {
		return nil, "price must be a positive USD amount (max 2 decimals)"
	}""")
open(p,"w").write(s)
p="internal/server/vendor_fee.go"; s=open(p).read()
s=s.replace("""	f, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("fee_usd")), 64)
	if err != nil || f < 0 || f > 100000 {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}
	cents := int64(f * 100)""",
"""	cents, err := parseDecimalUnits(r.FormValue("fee_usd"), 2)
	if err != nil || cents > 10000000 {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}""")
open(p,"w").write(s); plog("✅ product price + vendor fee: exact cents")

# ── orphan template ──
if os.path.exists("web/templates/page_withdraw.html"):
    used=any(re.search(r'a\.render\w*\(w,\s*"withdraw"', t) for t in SRC.values())
    routed=any(pth=="/withdraw" for _,pth,_ in routes)
    if not used and not routed:
        os.remove("web/templates/page_withdraw.html"); plog("🗑  removed orphan page_withdraw.html")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    plog("  ✅ "+" ".join(c))
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","internal/server","web/templates"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(ux,money): mint friction on gated renders; complete wallet re-render; exact decimal money parsing"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Done. Friction gaps closed only where POSTs are actually gated; money path is float-free.")
