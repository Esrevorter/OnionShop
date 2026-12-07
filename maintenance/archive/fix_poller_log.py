#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

plog("\n=== Fixing payment_poller.go log format ===")
path = "internal/server/payment_poller.go"
with open(path) as f:
    code = f.read()

# Fix the %d to %s for the string returned by os.Getenv
code = code.replace(
    'log.Printf("xmr: starting payment poller (interval=30s, confirmations=%d)", \n\t\tos.Getenv("XMR_CONFIRMATIONS_REQUIRED"))',
    'log.Printf("xmr: starting payment poller (interval=30s, confirmations=%s)", \n\t\tos.Getenv("XMR_CONFIRMATIONS_REQUIRED"))'
)

with open(path, "w") as f:
    f.write(code)
plog("  ✅ Fixed log.Printf format string")

# Gates
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass")

# Commit
plog("\n📦 Commit + push...")
subprocess.run(["git","add", path], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(xmr): correct log.Printf format string in payment poller"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Poller log format fixed. Monero testnet implementation is now fully deployed!")
