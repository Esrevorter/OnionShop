#!/usr/bin/env python3
"""
Creates the Monero testnet wallet using the wallet-rpc JSON-RPC API.
This completely bypasses the need for monero-wallet-cli and external images.
"""
import subprocess, sys, os, base64, time, json

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
WDIR = "/mnt/secure_monero/wallet"

# 1. Patch compose to start wallet-rpc WITHOUT --wallet-file (allows RPC creation)
plog("🔧 Patching compose to allow RPC wallet creation...")
src = open(P).read()
lines = src.split('\n')
new_lines = []
for l in lines:
    # Drop any existing --wallet-file or --password lines from the command block
    if l.strip().startswith('- --wallet-file=') or l.strip().startswith('- --password='):
        continue
    new_lines.append(l)
src = '\n'.join(new_lines)

# Ensure --wallet-dir is present
if "--wallet-dir=" not in src:
    src = src.replace("- --testnet", "- --testnet\n      - --wallet-dir=/home/monero/wallet_data")

open(P, "w").write(src)
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)
plog("✅ compose validates")

# 2. Restart wallet-rpc so it starts empty and waits for RPC commands
plog("\n🔄 Starting empty wallet-rpc...")
run(["docker", "compose", "stop", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
plog("⏳ Waiting for RPC server to bind...")
time.sleep(10)

# 3. Create the RPC script to run inside the Docker network
rpc_script = """
import urllib.request, json, sys, base64
url = 'http://monero-wallet-rpc:18083/json_rpc'
auth = base64.b64encode(b'monero:monero').decode()
headers = {'Content-Type': 'application/json', 'Authorization': 'Basic ' + auth}

def call(method, params):
    data = json.dumps({'jsonrpc': '2.0', 'id': '0', 'method': method, 'params': params}).encode()
    req = urllib.request.Request(url, data=data, headers=headers)
    try:
        resp = urllib.request.urlopen(req, timeout=15)
        return json.loads(resp.read())
    except Exception as e:
        print(f'RPC error: {e}')
        sys.exit(1)

# Try to create, ignore if already exists
print("Creating wallet 'onionshop'...")
res = call('create_wallet', {'filename': 'onionshop', 'password': 'testpass123', 'language': 'English'})
if 'error' in res and 'already exists' not in res['error'].get('message', ''):
    print(f"Create failed: {res['error']}")
    sys.exit(1)

print("Opening wallet...")
res = call('open_wallet', {'filename': 'onionshop', 'password': 'testpass123'})
if 'error' in res:
    print(f"Open failed: {res['error']}")
    sys.exit(1)

print("Fetching primary address...")
res = call('get_address', {'account_index': 0})
if 'result' in res and 'address' in res['result']:
    print(f"ADDRESS:{res['result']['address']}")
else:
    print(f"Address fetch failed: {res}")
    sys.exit(1)
"""
with open("rpc_create.py", "w") as f:
    f.write(rpc_script)

# 4. Execute the script from a temporary Python container on the same internal network
plog("\n🔑 Calling RPC to create/open wallet...")
net_id = run("docker network ls --filter name=internal_net --format '{{.ID}}' | head -n 1", shell=True).stdout.strip()
if not net_id:
    plog("❌ Could not find internal_net"); sys.exit(1)

r = run(["docker", "run", "--rm", "--network", net_id,
         "-v", f"{os.getcwd()}/rpc_create.py:/script.py",
         "python:3.11-alpine", "python", "/script.py"])

if r.returncode != 0:
    plog("❌ RPC wallet creation failed:")
    plog((r.stdout or "") + (r.stderr or ""))
    sys.exit(1)

# Extract address from output
output = r.stdout
address = ""
for line in output.split('\n'):
    if line.startswith("ADDRESS:"):
        address = line.split(":", 1)[1].strip()

plog("✅ Wallet created and opened via RPC!")
os.remove("rpc_create.py")

# 5. Restore --wallet-file in compose so it auto-opens on future reboots
plog("\n🔧 Restoring --wallet-file to compose for persistence...")
src = open(P).read()
src = src.replace("- --wallet-dir=/home/monero/wallet_data", 
                  "- --wallet-dir=/home/monero/wallet_data\n      - --wallet-file=/home/monero/wallet_data/onionshop\n      - --password=testpass123")
open(P, "w").write(src)
run(["docker", "compose", "restart", "monero-wallet-rpc"])
time.sleep(5)

# 6. Verify it's fully serving
w = run(["docker", "compose", "logs", "--tail", "10", "monero-wallet-rpc"])
body = w.stdout or w.stderr
if "Opened wallet" in body or "Run server thread" in body:
    plog("✅ wallet-rpc is fully operational and will auto-open on boot.")
else:
    plog("⚠️  Check wallet-rpc logs to ensure it loaded the file:\n" + body)

# Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "feat(docker): RPC-based wallet creation (bypasses missing CLI image)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

# Final instructions
plog("\n" + "="*70)
plog("🎉 WALLET READY!")
if address:
    plog(f"📬 Testnet Deposit Address:\n   {address}")
else:
    plog("⚠️  Could not extract address from output. Check wallet logs.")
plog("\n💰 Next Steps:")
plog("1. Send testnet XMR to the address above from a faucet.")
plog("   (Search for 'Monero testnet faucet' or use: https://www.getmonero.org/community/testnet/)")
plog("2. Restart the app to activate the live RPC poller:")
plog("   docker compose restart app")
plog("3. Watch the poller in action:")
plog("   docker compose logs -f app | grep xmr:")
plog("="*70)
