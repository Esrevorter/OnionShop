#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

def patch(path, pairs):
    s = open(path).read()
    for a, b in pairs:
        if a not in s: plog(f"  ⚠️  missing in {path}: {a[:50]!r}"); continue
        s = s.replace(a, b, 1); plog(f"  ✅ {path}: inner struct addr added")
    open(path, "w").write(s)

patch("internal/server/payment_poller.go", [
 ("\t\tvar o struct{\n\t\t\tid pgtype.UUID\n\t\t\tpico int64\n\t\t}",
  "\t\tvar o struct{\n\t\t\tid pgtype.UUID\n\t\t\tpico int64\n\t\t\taddr string\n\t\t}"),
])
patch("internal/server/vendor_fee.go", [
 ("\t\tvar p struct {\n\t\t\tid   pgtype.UUID\n\t\t\tpico int64\n\t\t}",
  "\t\tvar p struct {\n\t\t\tid   pgtype.UUID\n\t\t\tpico int64\n\t\t\taddr string\n\t\t}"),
])

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    plog("  ✅ "+" ".join(c))
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ app rebuilt")

subprocess.run(["git","add","internal/server/payment_poller.go","internal/server/vendor_fee.go",
                "internal/server/xmr_provider.go","web/templates/page_orders.html","web/templates/page_order_detail.html"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(xmr): subaddress payment matching; compact orders list + Pay action; 12h expiry"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Build green. Checkout → Pay action → regtest_pay_order.py → in_escrow (only on real subaddress payment).")
