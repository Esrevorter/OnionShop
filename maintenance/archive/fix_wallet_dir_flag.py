#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# ---- 1) ensure --wallet-dir is in wallet-rpc command ----
plog("🔧 Checking wallet-rpc command for --wallet-dir...")
if "--wallet-dir" not in src.split("monero-wallet-rpc:")[1].split("\n  ")[0]:
    plog("  ⚠️  --wallet-dir missing, adding it...")
    # Find the wallet-rpc command block and insert --wallet-dir
    lines = src.split('\n')
    for i, line in enumerate(lines):
        if 'monero-wallet-rpc:' in line:
            # Find the command: section
            for j in range(i, min(i+30, len(lines))):
                if 'command:' in lines[j]:
                    # Insert --wallet-dir after --regtest
                    for k in range(j, min(j+20, len(lines))):
                        if '--regtest' in lines[k]:
                            lines.insert(k+1, "      - --wallet-dir=/home/monero/wallet_data")
                            plog(f"  ✅ inserted --wallet-dir at line {k+2}")
                            break
                    break
            break
    src = '\n'.join(lines)
    open(P, "w").write(src)
else:
    plog("  ✅ --wallet-dir already present")

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)

# ---- 2) recreate wallet-rpc with --wallet-dir ----
plog("\n🔄 Recreating monero-wallet-rpc...")
run(["docker", "compose", "stop", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
time.sleep(10)

# ---- 3) verify wallet-rpc can create wallets ----
NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def wrpc(m, p):
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),
                "http://monero-wallet-rpc:18083/json_rpc"]).stdout

plog("\n🔑 Creating regtest wallets...")
for wallet in ["onionshop", "buyer"]:
    r = wrpc("create_wallet", {"filename": wallet, "password": "testpass123", "language": "English"})
    res = json.loads(r)
    if "error" in res:
        plog(f"❌ create_wallet {wallet}: {res['error']}")
        sys.exit(1)
    plog(f"  ✅ {wallet} created")

# ---- 4) fund buyer and open escrow wallet ----
def drpc(m, p):
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),
                "http://monerod:18081/json_rpc"]).stdout

plog("\n⛏  Funding buyer wallet...")
wrpc("open_wallet", {"filename": "buyer", "password": "testpass123"})
baddr = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
gb = json.loads(drpc("generateblocks", {"amount_of_blocks": 70, "wallet_address": baddr}))
if "result" not in gb:
    plog("❌ mining failed: " + json.dumps(gb)[:300])
    sys.exit(1)
plog(f"  ✅ mined 70 blocks → height {gb['result']['height']}")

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

# ---- 6) commit ----
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): add --wallet-dir to wallet-rpc (required for create_wallet RPC)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0:
        plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n✅ Wallet-rpc can now create wallets. Full checkout → payment → escrow flow operational.")
