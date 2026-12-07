#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# 1. Remove RPC_LOGIN environment variable
plog("🔧 Removing RPC_LOGIN environment variable...")
lines = src.split('\n')
new_lines = []
for l in lines:
    if 'RPC_LOGIN=' in l or 'RPC_LOGIN =' in l:
        continue
    new_lines.append(l)
src = '\n'.join(new_lines)

# 2. Add --disable-rpc-login to the command
plog("🔧 Adding --disable-rpc-login flag to wallet-rpc...")
if "--disable-rpc-login" not in src:
    src = src.replace("      - --rpc-bind-port=18083\n", 
                      "      - --rpc-bind-port=18083\n      - --disable-rpc-login\n")
open(P, "w").write(src)

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)
plog("✅ compose validates")

# 3. Force-recreate (not just restart) to apply new command
plog("\n🔄 Force-recreating wallet-rpc with auth disabled...")
run(["docker", "compose", "stop", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
time.sleep(10)

# 4. Verify RPC is accessible without auth
net = run("docker network ls --filter name=internal_net --format '{{.Name}}' | head -n 1", shell=True).stdout.strip()
plog(f"\n🔍 Testing RPC accessibility (network: {net})...")
test_payload = '{"jsonrpc":"2.0","id":"0","method":"get_version"}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", test_payload, "http://monero-wallet-rpc:18083/json_rpc"])
if "401" in r.stdout or "Unauthorized" in r.stdout:
    plog("❌ RPC still requires auth! Response: " + r.stdout[:200])
    plog("\n📋 Full wallet-rpc logs:")
    logs = run(["docker", "compose", "logs", "--tail", "20", "monero-wallet-rpc"])
    plog(logs.stdout or logs.stderr)
    sys.exit(1)
elif "result" in r.stdout:
    plog("✅ RPC accessible without auth!")
else:
    plog("⚠️  Unexpected response: " + r.stdout[:200])

# 5. Now create the wallet
plog("\n🔑 Creating wallet via RPC...")
payload_create = '{"jsonrpc":"2.0","id":"0","method":"create_wallet","params":{"filename":"onionshop","password":"testpass123","language":"English"}}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", payload_create, "http://monero-wallet-rpc:18083/json_rpc"])
plog("Create response: " + r.stdout)
if "error" in r.stdout and "already exists" not in r.stdout:
    plog("❌ create failed"); sys.exit(1)

# 6. Open wallet
plog("\n🔑 Opening wallet...")
payload_open = '{"jsonrpc":"2.0","id":"0","method":"open_wallet","params":{"filename":"onionshop","password":"testpass123"}}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", payload_open, "http://monero-wallet-rpc:18083/json_rpc"])
plog("Open response: " + r.stdout)
if "error" in r.stdout:
    plog("❌ open failed"); sys.exit(1)

# 7. Get address
plog("\n📬 Fetching deposit address...")
payload_addr = '{"jsonrpc":"2.0","id":"0","method":"get_address","params":{"account_index":0}}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", payload_addr, "http://monero-wallet-rpc:18083/json_rpc"])

import json
try:
    addr_data = json.loads(r.stdout)
    address = addr_data.get("result", {}).get("address", "")
    if address:
        plog("\n" + "="*70)
        plog("🎉 WALLET CREATED AND READY!")
        plog(f"📬 Your testnet deposit address:\n   {address}")
        plog("\n💰 Next Steps:")
        plog("1. Send testnet XMR to this address from a faucet:")
        plog("   https://www.getmonero.org/community/testnet/")
        plog("2. Restart the app to activate the payment poller:")
        plog("   docker compose restart app")
        plog("3. Watch the poller:")
        plog("   docker compose logs -f app | grep xmr:")
        plog("="*70)
        
        # Save address to file for reference
        with open("/mnt/secure_monero/wallet/onionshop.address.txt", "w") as f:
            f.write(address)
        plog(f"\n💾 Address saved to: /mnt/secure_monero/wallet/onionshop.address.txt")
    else:
        plog("⚠️  Could not extract address. Raw response: " + r.stdout)
except Exception as e:
    plog(f"⚠️  JSON parse error: {e}. Raw: " + r.stdout)

# 8. Restore --wallet-file for auto-open on reboot
plog("\n🔧 Restoring --wallet-file for persistence...")
src = open(P).read()
if "--wallet-file=/home/monero/wallet_data/onionshop" not in src:
    src = src.replace("      - --wallet-dir=/home/monero/wallet_data\n",
                      "      - --wallet-dir=/home/monero/wallet_data\n      - --wallet-file=/home/monero/wallet_data/onionshop\n      - --password=testpass123\n")
    open(P, "w").write(src)
    run(["docker", "compose", "restart", "monero-wallet-rpc"])
    time.sleep(5)
    plog("✅ wallet-rpc will auto-open on future reboots")

# 9. Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): disable RPC auth via --disable-rpc-login flag"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")
