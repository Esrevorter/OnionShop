#!/usr/bin/env python3
import subprocess, sys, os, base64, re, glob
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)
R=[]
def rep(m): R.append(m); print(m,flush=True)

T="web/templates/"
partial=open(T+"form_friction.html").read() if os.path.exists(T+"form_friction.html") else ""
partial_csrf="csrf_token" in partial
rep(f"friction partial emits csrf_token: {partial_csrf}")
rep("\n──── friction partial ────\n"+partial)

# ── 1) per-form CSRF evaluation + targeted fix ──
rep("\n──── POST form audit (per form) ────")
fixed=0
for f in sorted(glob.glob(T+"page_*.html")):
    t=open(f).read(); orig=t
    matches=list(re.finditer(r'<form\b([^>]*)>(.*?)</form>', t, re.S|re.I))
    inserts=[]
    for m in matches:
        attrs, body = m.group(1), m.group(2)
        if not re.search(r'method\s*=\s*["\']?post', attrs, re.I): continue
        action=(re.search(r'action\s*=\s*"([^"]*)"', attrs) or [None,"(same page)"])[1]
        lit="csrf_token" in body
        fric='{{template "friction"' in body
        ok = lit or (fric and partial_csrf)
        if not ok:
            rep(f"  FIX  {os.path.basename(f)} → {action}  (no token, no friction)")
            inserts.append(m.start(2))
            fixed+=1
        else:
            rep(f"  ok   {os.path.basename(f)} → {action}  [{'literal' if lit else 'via friction'}]")
    for pos in reversed(inserts):
        t = t[:pos] + '\n        <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">' + t[pos:]
    if t!=orig: open(f,"w").write(t)
rep(f"\nforms fixed: {fixed}")

# ── 2) missing <thead> on item tables ──
rep("\n──── table semantics ────")
for name in ["page_checkout.html","page_order_detail.html","page_cart.html"]:
    p=T+name
    if not os.path.exists(p): continue
    t=open(p).read()
    if "<table" in t and "<thead" not in t:
        m=re.search(r'(<table[^>]*>\s*)(<tbody>)', t)
        if m:
            firstrow=re.search(r'<tr>(.*?)</tr>', t[m.end():], re.S)
            cols=len(re.findall(r'<td', firstrow.group(1))) if firstrow else 2
            head='<thead><tr><th>Item</th><th style="text-align:right;">Amount</th></tr></thead>\n      ' if cols==2 else '<thead><tr>'+''.join(f'<th>Column {i+1}</th>' for i in range(cols))+'</tr></thead>\n      '
            t=t[:m.end(1)]+head+t[m.end(1):]
            open(p,"w").write(t); rep(f"  FIX  {name}: added <thead> ({cols} cols)")
        else:
            rep(f"  note {name}: table without tbody anchor; left untouched")

# ── 3) friction mint verification (GET must mint) ──
rep("\n──── friction mint verification ────")
src={}
for f in glob.glob("internal/server/*.go"):
    if f.endswith("_test.go"): continue
    src[f]=open(f).read()
def funcs(text):
    out=[]
    for m in re.finditer(r'func (\([^)]*\) )?(\w+)\([^)]*\)[^{]*\{', text):
        start=m.start(); depth=0; i=text.index("{",m.start())
        j=i
        while j<len(text):
            if text[j]=="{": depth+=1
            elif text[j]=="}":
                depth-=1
                if depth==0: break
            j+=1
        out.append((m.group(2), text[start:j+1]))
    return out
for f in sorted(glob.glob(T+"page_*.html")):
    t=open(f).read()
    if '{{template "friction"' not in t: continue
    name=os.path.basename(f)[5:-5]
    mints=[]
    for path,text in src.items():
        for fn,body in funcs(text):
            if re.search(r'render(As)?\(w,\s*"'+re.escape(name)+r'"', body):
                mints.append((fn, "newChallenge" in body))
    if not mints: rep(f"  ?    {name}: no renderer found")
    for fn,ok in mints:
        rep(f"  {'OK  ' if ok else 'GAP '} {name} ← {fn}() {'mints challenge' if ok else 'DOES NOT mint'}")

# ── 4) CSRF middleware evidence ──
rep("\n──── CSRF enforcement ────")
for path,text in src.items():
    for fn,body in funcs(text):
        if "CSRF" in fn and ("Protect" in fn or "Middleware" in fn):
            rep(f"\n{path}::{fn}\n"+body[:1800])

open("ui_fix_report.txt","w").write("\n".join(R))
plog(f"\n📄 ui_fix_report.txt ({os.path.getsize('ui_fix_report.txt')} bytes)")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","web/templates"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(ux): per-form CSRF protection where genuinely missing; table thead semantics"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Done. Upload ui_fix_report.txt if any GAP rows remain (friction minting).")
