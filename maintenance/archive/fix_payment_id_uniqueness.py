#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- 1) provider: payment id = order UUID (globally unique), not subaddress index ----
plog("🔧 xmr_provider.go: payment id → order UUID...")
p = "internal/server/xmr_provider.go"
src = open(p).read()
a = "return resp.Address, strconv.Itoa(resp.AddressIndex), nil"
b = "return resp.Address, uuidString(orderID), nil"
if a in src:
    src = src.replace(a, b, 1); plog("  ✅ RPC provider")
m = 'return "4" + strings.Repeat("0", 94), "mock_pid", nil'
n = 'return "4" + strings.Repeat("0", 94), uuidString(orderID), nil'
if m in src:
    src = src.replace(m, n, 1); plog("  ✅ Mock provider")
open(p, "w").write(src)

# ---- 2) migration 0016: widen address/payment columns to TEXT ----
up = """-- Testnet/stagenet addresses exceed mainnet length; payment id is now an order UUID.
ALTER TABLE orders ALTER COLUMN xmr_address TYPE TEXT;
ALTER TABLE orders ALTER COLUMN xmr_payment_id TYPE TEXT;
"""
down = """ALTER TABLE orders ALTER COLUMN xmr_address TYPE VARCHAR(128);
ALTER TABLE orders ALTER COLUMN xmr_payment_id TYPE VARCHAR(128);
"""
os.makedirs("db/migrations", exist_ok=True)
open("db/migrations/0016_widen_xmr_columns.up.sql","w").write(up)
open("db/migrations/0016_widen_xmr_columns.down.sql","w").write(down)
r = run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=up)
if r.returncode != 0: plog("❌ migration: " + (r.stderr or "")); sys.exit(1)
plog("  ✅ migration 0016 applied")

# ---- 3) gates + recreate app ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass, app recreated")

# ---- 4) commit + push + verify ----
subprocess.run(["git","add",p,"db/migrations/0016_widen_xmr_columns.up.sql","db/migrations/0016_widen_xmr_columns.down.sql"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(xmr): payment id = order UUID (unique across wallet resets); widen xmr columns"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")

plog("\n✅ Fixed. Retry checkout — the UNIQUE constraint is now satisfied by the order UUID.")
plog("Then: python3 regtest_pay_order.py")
