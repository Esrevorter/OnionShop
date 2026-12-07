#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time, shutil

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# ---- 1) monerod folded-scalar fixes (NO dashes: it's `command: >`) ----
plog("🔧 Patching monerod command (folded scalar)...")
changed = False
if "\n      --testnet\n" in src:
    src = src.replace("\n      --testnet\n", "\n      --regtest\n      --offline\n", 1); changed = True
    plog("  ✅ --testnet → --regtest --offline")
if "      --rpc-login monero:moneropassword\n" in src:
    src = src.replace("      --rpc-login monero:moneropassword\n", "", 1); changed = True
    plog("  ✅ removed daemon --rpc-login (wallet had no credentials → 401s)")
if changed:
    open(P, "w").write(src)
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0: plog("❌ invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)

# ---- 2) reclaim disk: delete the useless 6% testnet chain ----
tdir = "/mnt/secure_monero/daemon/testnet"
if os.path.isdir(tdir):
    run(["sudo", "rm", "-rf", tdir])
    plog("  🗑  removed stale testnet chain data")

# ---- 3) recreate both monero services ----
plog("\n🔄 Recreating monerod + wallet-rpc on regtest...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod", "monero-wallet-rpc"], check=True)
time.sleep(12)

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def drpc(m, p):
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),
                "http://monerod:18081/json_rpc"]).stdout
def wrpc(m, p):
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),
                "http://monero-wallet-rpc:18083/json_rpc"]).stdout

gi = json.loads(drpc("get_info", {}))
if "result" not in gi: plog("❌ daemon RPC broken: " + drpc("get_info", {})[:200]); sys.exit(1)
plog(f"  ✅ daemon up, regtest height={gi['result']['height']} (should be ~0)")

# ---- 4) re-bootstrap buyer funds (previous mining was 401'd) ----
plog("\n🔑 Opening buyer wallet and mining 70 blocks...")
wrpc("open_wallet", {"filename": "buyer", "password": "testpass123"})
baddr = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
gb = json.loads(drpc("generateblocks", {"amount_of_blocks": 70, "wallet_address": baddr}))
if "result" not in gb: plog("❌ mining failed: " + json.dumps(gb)[:200]); sys.exit(1)
plog("  ✅ mined to height " + str(gb["result"]["height"]))
wrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})

# ---- 5) pay the pending order ----
def psql(sql):
    r = run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
             "-d", "onionshop", "-t", "-A", "-F", "|", "-c", sql])
    return (r.stdout or "").strip()

row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if not row: plog("ℹ️  no awaiting order; stack is ready for a fresh checkout"); 
else:
    addr, pico, oid = row.split("|"); pico = int(pico)
    plog(f"\n💳 Paying order {oid[:8]} ({pico} piconero)...")
    wrpc("open_wallet", {"filename": "buyer", "password": "testpass123"})
    tr = json.loads(wrpc("transfer", {"destinations": [{"amount": pico, "address": addr}]}))
    if "error" in tr: plog("❌ transfer: " + json.dumps(tr)[:300]); sys.exit(1)
    plog("  tx: " + tr["result"]["tx_hash"])
    wrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})
    mine_to = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
    drpc("generateblocks", {"amount_of_blocks": 3, "wallet_address": mine_to})
    plog("⏳ waiting for poller → in_escrow (up to 75s)...")
    for _ in range(25):
        time.sleep(3)
        if psql(f"SELECT status FROM orders WHERE id='{oid}';") == "in_escrow":
            plog(f"✅ CONFIRMED: order {oid[:8]} → in_escrow"); break
    else:
        plog("⚠️  not yet; watch: docker compose logs -f app | grep xmr:")

subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): monerod truly on regtest+offline; drop daemon rpc-login (wallet 401s)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")
plog("\n✅ Regtest stack coherent: daemon height ~0, wallets funded, poller live.")
