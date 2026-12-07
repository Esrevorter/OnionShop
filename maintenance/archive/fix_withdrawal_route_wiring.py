#!/usr/bin/env python3
import subprocess, sys, os, base64, re
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)

# 1) router.go: remove premature/unsafe registrations
p="internal/server/router.go"; s=open(p).read()
before=s
lines=[l for l in s.split("\n")
       if "a.RegisterWithdrawalRoutes(" not in l
       and "a.registerWalletRoutes(" not in l
       and "a.vendor.(WithdrawalStore)" not in l]
s="\n".join(lines)
if s!=before: open(p,"w").write(s); plog("✅ router.go: removed premature wallet/withdrawal wiring")
else: plog("ℹ️  router.go already clean")

# 2) auth_handlers.go: register AFTER a.vendor = catalog, with safe assertion
p="internal/server/auth_handlers.go"; s=open(p).read()
anchor="\ta.registerVendorRoutes(r)\n\ta.registerCatalogRoutes(r)\n\treturn nil"
add=("\ta.registerVendorRoutes(r)\n\ta.registerCatalogRoutes(r)\n"
     "\ta.registerWalletRoutes(r)\n"
     "\tif ws, ok := catalog.(WithdrawalStore); ok {\n"
     "\t\ta.RegisterWithdrawalRoutes(r, ws)\n"
     "\t}\n\treturn nil")
if "a.RegisterWithdrawalRoutes(r, ws)" not in s:
    if anchor in s:
        s=s.replace(anchor,add,1); open(p,"w").write(s); plog("✅ auth: wallet+withdrawal routes registered post-catalog")
    else:
        plog("❌ anchor not found in RegisterAuthRoutesFull"); sys.exit(1)
else:
    plog("ℹ️  auth wiring already present")

# 3) withdrawal_handlers.go: /wallet owned solely by ledger wallet page
p="internal/server/withdrawal_handlers.go"; s=open(p).read()
dup='\tr.Method(http.MethodGet, "/wallet", anyUser(http.HandlerFunc(a.handleWallet)))\n'
if dup in s:
    s=s.replace(dup,"",1); open(p,"w").write(s); plog("✅ removed duplicate /wallet route")
else:
    plog("ℹ️  no duplicate /wallet route")

plog("\n🔍 wiring check:")
plog(run(["grep","-n","registerWalletRoutes\\|RegisterWithdrawalRoutes","internal/server/router.go","internal/server/auth_handlers.go","internal/server/withdrawal_handlers.go"]).stdout)

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    plog("  ✅ "+" ".join(c))
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
plog("  ✅ app rebuilt + recreated")

subprocess.run(["git","add","-A","internal/server"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(routes): register wallet/withdrawals after catalog assignment (safe assertion; no nil panic)"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Tests green. Wallet = ledger balance; withdrawals mount only when the store supports them.")
