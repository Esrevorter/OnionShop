#!/usr/bin/env python3
import subprocess, sys, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
if not NET:
    plog("❌ internal_net not found"); sys.exit(1)

# ---- 1) Check monerod status ----
plog("🔍 Checking monerod status...")
ps = run(["docker", "compose", "ps", "monerod"])
plog(ps.stdout)

logs = run(["docker", "compose", "logs", "--tail", "20", "monerod"])
body = logs.stdout or logs.stderr
if "core RPC server started ok" not in body:
    plog("⚠️  monerod RPC not started. Last 20 lines:")
    plog(body)
    plog("\n🔄 Restarting monerod...")
    run(["docker", "compose", "restart", "monerod"])
    time.sleep(15)

# ---- 2) Test daemon RPC from wallet-rpc's network perspective ----
plog("\n🔍 Testing daemon RPC reachability...")
drpc = run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
            "-H", "Content-Type: application/json",
            "-d", '{"jsonrpc":"2.0","id":"0","method":"get_info"}',
            "http://monerod:18081/json_rpc"])
if "result" not in drpc.stdout:
    plog("❌ monerod unreachable from internal_net:")
    plog(drpc.stdout[:300])
    
    # Check if monerod is on internal_net
    inspect = run(["docker", "inspect", "onionshop-monerod-1", "--format={{json .NetworkSettings.Networks}}"])
    plog("monerod networks: " + inspect.stdout[:500])
    
    if "internal_net" not in inspect.stdout:
        plog("⚠️  monerod is NOT on internal_net! Adding it now...")
        run(["docker", "network", "connect", NET, "onionshop-monerod-1"])
        time.sleep(3)
        drpc = run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                    "-H", "Content-Type: application/json",
                    "-d", '{"jsonrpc":"2.0","id":"0","method":"get_info"}',
                    "http://monerod:18081/json_rpc"])
        if "result" not in drpc.stdout:
            plog("❌ still unreachable"); sys.exit(1)
    
plog("✅ monerod RPC reachable")

# ---- 3) Now retry the payment ----
def wrpc(method, params):
    payload = json.dumps({"jsonrpc": "2.0", "id": "0", "method": method, "params": params})
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", payload,
                "http://monero-wallet-rpc:18083/json_rpc"]).stdout

def psql(sql):
    r = run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
             "-d", "onionshop", "-t", "-A", "-F", "|", "-c", sql])
    return (r.stdout or "").strip()

row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders "
           "WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if not row:
    plog("❌ no awaiting_payment order found"); sys.exit(1)
addr, pico, oid = row.split("|")
pico = int(pico)
plog(f"\n💳 Order {oid[:8]} → {pico} piconero to {addr}")

wrpc("open_wallet", {"filename": "buyer", "password": "testpass123"})
r = json.loads(wrpc("transfer", {"destinations": [{"amount": pico, "address": addr}]}))
if "error" in r:
    plog("❌ transfer failed: " + json.dumps(r)[:300])
    sys.exit(1)
plog("  tx: " + r["result"]["tx_hash"])

wrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})
mine_to = json.loads(wrpc("get_address", {"account_index": 0}))["result"]["address"]
drpc2 = run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
             "-H", "Content-Type: application/json",
             "-d", json.dumps({"jsonrpc":"2.0","id":"0","method":"generateblocks",
                              "params":{"amount_of_blocks":3,"wallet_address":mine_to}}),
             "http://monerod:18081/json_rpc"])
d = json.loads(drpc2.stdout)
plog("⛏  mined 3 blocks → height " + str(d.get("result", {}).get("height")))

plog("\n⏳ waiting for poller to confirm (up to 75s)...")
for _ in range(25):
    time.sleep(3)
    st = psql(f"SELECT status FROM orders WHERE id='{oid}';")
    if st == "in_escrow":
        plog(f"✅ CONFIRMED: order {oid[:8]} → in_escrow")
        sys.exit(0)
plog("⚠️  not confirmed yet. Watch: docker compose logs -f app | grep xmr:")
sys.exit(2)
