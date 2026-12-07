#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

HOST_D, HOST_W = "/mnt/secure_monero/daemon", "/mnt/secure_monero/wallet"
P = "docker-compose.yml"

# ---- 1) stop + wipe monero storage (clean slate) ----
plog("🛑 Stopping monero services...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
plog("🧹 Wiping monero storage (regtest data has no value)...")
run(["sudo", "sh", "-c", f"rm -rf {HOST_D} {HOST_W}"])
for d in (HOST_D, HOST_W):
    os.makedirs(d, exist_ok=True)
    run(["sudo", "chown", "-R", "1000:1000", d])
plog("  ✅ fresh empty dirs, uid 1000")

subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod", "monero-wallet-rpc"], check=True)
time.sleep(12)

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def rpc(url, m, p, tries=8, wait=4, mt=180):
    for _ in range(tries):
        o = (run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "--max-time", str(mt),
                  "-X", "POST", "-H", "Content-Type: application/json",
                  "-d", json.dumps({"jsonrpc": "2.0", "id": "0", "method": m, "params": p}), url]).stdout or "").strip()
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None
W, D = "http://monero-wallet-rpc:18083/json_rpc", "http://monerod:18081/json_rpc"

gi = rpc(D, "get_info", {}, tries=8, mt=15)
if not gi or "result" not in gi: plog("❌ daemon down"); sys.exit(1)
plog(f"  ✅ daemon fresh: height={gi['result']['height']} nettype={gi['result'].get('nettype')}")

# ---- 2) wallets: create, tolerate 'Already exists' case-insensitively, else open ----
plog("\n🔑 Creating wallets on clean slate...")
for wn in ["onionshop", "buyer"]:
    r = rpc(W, "create_wallet", {"filename": wn, "password": "testpass123", "language": "English"}, tries=3)
    msg = (r or {}).get("error", {}).get("message", "").lower()
    if r and "error" in r and "already exists" not in msg:
        plog(f"❌ {wn}: {r['error']}"); sys.exit(1)
    if "already exists" in msg:
        rpc(W, "open_wallet", {"filename": wn, "password": "testpass123"})
    plog(f"  ✅ {wn}")

# ---- 3) fund buyer, open escrow ----
rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
b = rpc(W, "get_address", {"account_index": 0})
gb = rpc(D, "generateblocks", {"amount_of_blocks": 70, "wallet_address": b["result"]["address"]}, tries=3)
if not gb or "result" not in gb: plog("❌ mining: " + str(gb)); sys.exit(1)
bal = rpc(W, "get_balance", {"account_index": 0})
plog(f"  ⛏  height {gb['result']['height']} | buyer unlocked {bal['result']['unlocked_balance']/1e12:.4f} XMR")
rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})

# ---- 4) retire stale awaiting orders (their subaddresses died with the wipe) ----
def psql(sql):
    return (run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
                 "-d", "onionshop", "-t", "-A", "-c", sql]).stdout or "").strip()
n = psql("UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment';")
plog(f"\n🗑  retired stale awaiting_payment orders (rows: {n or '0'}) — their subaddresses no longer exist")

# ---- 5) commit + push + verify (last run died before committing) ----
plog("\n📦 Commit + push + verify...")
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): regtest+offline monerod (no DNS flags, 4g), canonical wallet-rpc dir mode"], check=True)
    pr = run(["git"] + GIT_AUTH + ["push"])
    if pr.returncode != 0: plog("❌ push: " + (pr.stderr or "")[:300]); sys.exit(1)
run(["git"] + GIT_AUTH + ["fetch", "origin"])
if run(["git", "rev-parse", "HEAD"]).stdout.strip() == run(["git", "rev-parse", "origin/main"]).stdout.strip():
    plog("  ✅ VERIFIED origin/main == HEAD")
else:
    plog("  ❌ divergence persists"); sys.exit(1)

plog("\n✅ Clean regtest slate: fresh chain, fresh wallets, buyer funded, escrow open.")
plog("Next: create a NEW checkout in the UI, then: python3 regtest_pay_order.py")
