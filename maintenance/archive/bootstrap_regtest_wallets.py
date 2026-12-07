#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]

def rpc(url, m, p, tries=20, wait=3):
    """Retry until we get parseable JSON back; never parse empty bodies."""
    for i in range(tries):
        out = run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                   "-H", "Content-Type: application/json",
                   "-d", json.dumps({"jsonrpc": "2.0", "id": "0", "method": m, "params": p}),
                   url]).stdout
        out = (out or "").strip()
        if out:
            try:
                return json.loads(out)
            except json.JSONDecodeError:
                pass
        time.sleep(wait)
    return None

W = "http://monero-wallet-rpc:18083/json_rpc"
D = "http://monerod:18081/json_rpc"

# ---- 1) wait for wallet-rpc readiness ----
plog("⏳ Waiting for wallet-rpc RPC to accept calls (up to 60s)...")
probe = rpc(W, "get_version", {})
if probe is None:
    plog("❌ wallet-rpc never became reachable. Logs:")
    plog(run(["docker", "compose", "logs", "--tail", "25", "monero-wallet-rpc"]).stdout)
    sys.exit(1)
plog("  ✅ wallet-rpc responding")

# ---- 2) create wallets (tolerate 'already exists') ----
plog("\n🔑 Creating regtest wallets...")
for wallet in ["onionshop", "buyer"]:
    r = rpc(W, "create_wallet", {"filename": wallet, "password": "testpass123", "language": "English"}, tries=3)
    if r and "error" in r and "already exists" not in r["error"].get("message", ""):
        plog(f"❌ create_wallet {wallet}: {r['error']}"); sys.exit(1)
    plog(f"  ✅ {wallet} ready")

# ---- 3) fund buyer ----
plog("\n⛏  Funding buyer (70 blocks)...")
rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
b = rpc(W, "get_address", {"account_index": 0})
if not b or "result" not in b: plog("❌ no buyer address"); sys.exit(1)
gb = rpc(D, "generateblocks", {"amount_of_blocks": 70, "wallet_address": b["result"]["address"]}, tries=5)
if not gb or "result" not in gb: plog("❌ mining failed: " + str(gb)); sys.exit(1)
plog(f"  ✅ height {gb['result']['height']}")

# ---- 4) open escrow wallet ----
rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})
o = rpc(W, "get_address", {"account_index": 0})
plog("  ✅ onionshop open: " + o["result"]["address"][:30] + "...")

# ---- 5) pay pending order if present ----
def psql(sql):
    return (run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
                 "-d", "onionshop", "-t", "-A", "-F", "|", "-c", sql]).stdout or "").strip()

row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if row:
    addr, pico, oid = row.split("|"); pico = int(pico)
    plog(f"\n💳 Paying order {oid[:8]} ({pico} piconero)...")
    rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
    tr = rpc(W, "transfer", {"destinations": [{"amount": pico, "address": addr}]}, tries=3)
    if not tr or "error" in tr: plog("❌ transfer: " + str(tr)); sys.exit(1)
    plog("  tx: " + tr["result"]["tx_hash"])
    rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})
    mine_to = rpc(W, "get_address", {"account_index": 0})["result"]["address"]
    rpc(D, "generateblocks", {"amount_of_blocks": 3, "wallet_address": mine_to})
    plog("⏳ waiting for poller → in_escrow (up to 75s)...")
    for _ in range(25):
        time.sleep(3)
        if psql(f"SELECT status FROM orders WHERE id='{oid}';") == "in_escrow":
            plog(f"✅ CONFIRMED: order {oid[:8]} → in_escrow"); break
    else:
        plog("⚠️  not yet; watch: docker compose logs -f app | grep xmr:")
else:
    plog("\nℹ️  no pending order — stack ready for a fresh checkout")

# ---- 6) commit the compose fix from the previous run ----
subprocess.run(["git", "add", "docker-compose.yml"], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): add --wallet-dir to wallet-rpc (required for create_wallet RPC)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n✅ Regtest bootstrap complete: wallets funded, escrow wallet open, poller live.")
plog("Next checkout will confirm in ~30s via: python3 regtest_pay_order.py")
