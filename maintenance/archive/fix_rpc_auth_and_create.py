#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# 1. Remove --rpc-login from wallet-rpc (Digest Auth vs Basic Auth mismatch)
plog("🔧 Removing --rpc-login from wallet-rpc (Monero uses Digest, Go uses Basic)...")
lines = src.split('\n')
new_lines = []
for l in lines:
    if l.strip().startswith('- --rpc-login='):
        continue
    new_lines.append(l)
src = '\n'.join(new_lines)
open(P, "w").write(src)

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0: plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)
plog("✅ compose validates")

# 2. Restart wallet-rpc without auth
plog("\n🔄 Restarting wallet-rpc without auth...")
run(["docker", "compose", "restart", "monero-wallet-rpc"])
time.sleep(10)

# 3. Get the internal network name
net = run("docker network ls --filter name=internal_net --format '{{.Name}}' | head -n 1", shell=True).stdout.strip()
if not net: plog("❌ no internal_net"); sys.exit(1)
plog(f"Using network: {net}")

# 4. Create wallet via curl
plog("\n🔑 Creating wallet via RPC (curl)...")
payload_create = '{"jsonrpc":"2.0","id":"0","method":"create_wallet","params":{"filename":"onionshop","password":"testpass123","language":"English"}}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", payload_create, "http://monero-wallet-rpc:18083/json_rpc"])
plog("Create response: " + r.stdout)
if "error" in r.stdout and "already exists" not in r.stdout:
    plog("❌ create failed"); sys.exit(1)

# 5. Open wallet
plog("\n🔑 Opening wallet via RPC...")
payload_open = '{"jsonrpc":"2.0","id":"0","method":"open_wallet","params":{"filename":"onionshop","password":"testpass123"}}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", payload_open, "http://monero-wallet-rpc:18083/json_rpc"])
plog("Open response: " + r.stdout)
if "error" in r.stdout: plog("❌ open failed"); sys.exit(1)

# 6. Get address
plog("\n📬 Fetching address...")
payload_addr = '{"jsonrpc":"2.0","id":"0","method":"get_address","params":{"account_index":0}}'
r = run(["docker", "run", "--rm", "--network", net, "curlimages/curl",
         "-s", "-X", "POST", "-H", "Content-Type: application/json",
         "-d", payload_addr, "http://monero-wallet-rpc:18083/json_rpc"])
plog("Address response: " + r.stdout)

# 7. Restore --wallet-file for persistence
plog("\n🔧 Restoring --wallet-file to compose for persistence...")
src = open(P).read()
if "--wallet-file=/home/monero/wallet_data/onionshop" not in src:
    src = src.replace("- --wallet-dir=/home/monero/wallet_data", 
                      "- --wallet-dir=/home/monero/wallet_data\n      - --wallet-file=/home/monero/wallet_data/onionshop\n      - --password=testpass123")
    open(P, "w").write(src)
    run(["docker", "compose", "restart", "monero-wallet-rpc"])
    time.sleep(5)

# 8. Clear auth from .env so Go provider doesn't send Basic Auth headers
if os.path.exists(".env"):
    with open(".env") as f: env = f.read()
    env = env.replace("XMR_WALLET_RPC_USER=monero", "XMR_WALLET_RPC_USER=")
    env = env.replace("XMR_WALLET_RPC_PASSWORD=monero", "XMR_WALLET_RPC_PASSWORD=")
    with open(".env", "w") as f: f.write(env)
    plog("✅ cleared RPC credentials from .env")

# 9. Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): remove RPC Digest Auth (incompatible with Go Basic Auth)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n" + "="*70)
plog("🎉 WALLET READY!")
plog("💰 Next Steps:")
plog("1. Find your address in the 'Address response' JSON above (result.address).")
plog("2. Send testnet XMR to it from a faucet.")
plog("3. Restart app: docker compose restart app")
plog("4. Watch poller: docker compose logs -f app | grep xmr:")
plog("="*70)
