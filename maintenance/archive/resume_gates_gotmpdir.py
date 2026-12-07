#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- exec-allowed Go temp dir (Whonix /tmp is noexec) ----
GOTMP = os.path.expanduser("~/.gotmp")
os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)
plog(f"🔧 Using GOTMPDIR={GOTMP} (exec-allowed)...")

plog("\n🧪 Gates (with GOTMPDIR)...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    plog("  ✅ "+" ".join(c))
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ app rebuilt + recreated")

# ---- commit the payment-id + migration change (interrupted earlier) ----
plog("\n📦 Commit + push + verify...")
subprocess.run(["git","add","internal/server/xmr_provider.go",
                "db/migrations/0016_widen_xmr_columns.up.sql",
                "db/migrations/0016_widen_xmr_columns.down.sql"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(xmr): payment id = order UUID (unique across wallet resets); widen xmr columns"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
else:
    plog("  ℹ️  already committed")

plog("\n✅ Gates green. Retry checkout → then python3 regtest_pay_order.py")
plog("Tip: export GOTMPDIR=~/.gotmp in your shell profile so future go test runs work on Whonix.")
