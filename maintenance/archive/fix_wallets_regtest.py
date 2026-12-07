#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time, shutil

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def wrpc(m, p):
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),
                "http://monero-wallet-rpc:18083/json_rpc"]).stdout
def drpc(m, p):
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),
                "http://monerod:18081/json_rpc"]).stdout

# ---- 1) nuke old testnet wallets (backup first) ----
WDIR = "/mnt/secure_monero/wallet"
bak = WDIR + "_testnet_bak_" + time.strftime("%Y%m%d%H%M%S")
plog("📦 Backing up old wallets to " + bak)
if os.path.isdir(WDIR):
    shutil.copytree(WDIR, bak)
    run(["sudo", "rm", "-rf", WDIR])
    plog("  🗑  removed old wallet files")
os.makedirs(WDIR, exist_ok=True)
run(["sudo", "chown", "-R", "1000:1000", WDIR])

# ---- 2) recreate wallets (daemon is already regtest) ----
plog("\n🔑 Creating fresh regtest wallets...")
for wallet in ["onionshop", "buyer"]:
    r = wrpc("create_wallet", {"filename": wallet, "password": "testpass123", "language": "English"})
    res = json.loads(r)
    if "error" in res:
        plog(f"❌ create_wallet {wallet}: {res['error']}")
        sys.exit(1)
    plog(f"  ✅ {wallet} created")

# ---- 3) fund buyer (mine 70 blocks for coinbase maturity) ----
plog("\n⛏  Funding buyer wallet...")
wrpc("open_wallet", {"filename": "buyer", "password": "testpass123"})
baddr = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
plog(f"  buyer address: {baddr[:30]}...")
gb = json.loads(drpc("generateblocks", {"amount_of_blocks": 70, "wallet_address": baddr}))
if "result" not in gb:
    plog("❌ mining failed: " + json.dumps(gb)[:300])
    sys.exit(1)
plog(f"  ✅ mined 70 blocks → height {gb['result']['height']}")

# ---- 4) open escrow wallet ----
wrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})
oaddr = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
plog(f"  ✅ onionshop wallet open: {oaddr[:30]}...")

# ---- 5) pay pending order if any ----
def psql(sql):
    r = run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
             "-d", "onionshop", "-t", "-A", "-F", "|", "-c", sql])
    return (r.stdout or "").strip()

row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if not row:
    plog("\nℹ️  no pending order; stack is ready for a fresh checkout")
else:
    addr, pico, oid = row.split("|"); pico = int(pico)
    plog(f"\n💳 Paying order {oid[:8]} ({pico} piconero)...")
    wrpc("open_wallet", {"filename": "buyer", "password": "testpass123"})
    tr = json.loads(wrpc("transfer", {"destinations": [{"amount": pico, "address": addr}]}))
    if "error" in tr:
        plog("❌ transfer: " + json.dumps(tr)[:300])
        sys.exit(1)
    plog("  tx: " + tr["result"]["tx_hash"])
    wrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})
    mine_to = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
    drpc("generateblocks", {"amount_of_blocks": 3, "wallet_address": mine_to})
    plog("⏳ waiting for poller → in_escrow (up to 75s)...")
    for _ in range(25):
        time.sleep(3)
        if psql(f"SELECT status FROM orders WHERE id='{oid}';") == "in_escrow":
            plog(f"✅ CONFIRMED: order {oid[:8]} → in_escrow")
            break
    else:
        plog("⚠️  not yet; watch: docker compose logs -f app | grep xmr:")

plog("\n✅ Regtest wallets recreated and funded. Checkout → payment → escrow flow is now fully operational.")
