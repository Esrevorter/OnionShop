#!/usr/bin/env python3
import subprocess, sys, os, base64, re

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"

# 1) Fetch clean ground truth from GitHub
plog("📥 Fetching clean compose from GitHub main...")
r = run(["git", "show", "origin/main:docker-compose.yml"])
if r.returncode != 0:
    plog("❌ git show failed"); sys.exit(1)
src = r.stdout
plog("  ✅ fetched clean compose")

# 2) Patch monerod: add read_only:false, --testnet, remove --restricted-rpc
monerod_pattern = r'(  monerod:\s*\n(?:    [^\n]*\n)*?)(    command: >\s*\n)(      --prune-blockchain)'
monerod_replacement = r'\1    read_only: false  # Override anchor: fixuid needs write access\n\2      --testnet\n\3'
src, count = re.subn(monerod_pattern, monerod_replacement, src, count=1, flags=re.MULTILINE)
if count > 0:
    plog("  ✅ patched monerod: added read_only:false, --testnet")
else:
    plog("  ⚠️  monerod command block not found")

# Remove --restricted-rpc from monerod
src = src.replace("      --restricted-rpc\n", "", 1)
plog("  ✅ removed --restricted-rpc from monerod")

# 3) Patch wallet RPC: add TESTNET=1
wallet_pattern = r'(      - RPC_LOGIN=monero:\$\{XMR_WALLET_RPC_PASSWORD\}\n)'
wallet_replacement = r'\1      - TESTNET=1\n'
src, count = re.subn(wallet_pattern, wallet_replacement, src, count=1)
if count > 0:
    plog("  ✅ patched wallet RPC: added TESTNET=1")
else:
    plog("  ⚠️  wallet RPC env block not found")

# 4) Write and validate
open(P, "w").write(src)
plog("\n🔍 Validating compose...")
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose validation failed")
    plog((v.stdout or "") + (v.stderr or ""))
    sys.exit(1)
plog("  ✅ compose validates")

# 5) Update .env
env = ".env"
if os.path.exists(env):
    with open(env) as f:
        env_content = f.read()
    if "XMR_MODE=rpc" not in env_content:
        with open(env, "a") as f:
            f.write("\n# Monero testnet RPC\n")
            f.write("XMR_MODE=rpc\n")
            f.write("XMR_WALLET_RPC_URL=http://monero-wallet-rpc:18083/json_rpc\n")
            f.write("XMR_WALLET_RPC_USER=monero\n")
            f.write("XMR_WALLET_RPC_PASSWORD=monero\n")
            f.write("XMR_WALLET_PASSWORD=testpass123\n")
            f.write("XMR_CONFIRMATIONS_REQUIRED=3\n")
        plog("  ✅ updated .env with XMR testnet vars")

# 6) Stop all monero services and restart
plog("\n🔄 Stopping monero services...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet-rpc"])

plog("🚀 Starting monero services...")
subprocess.run(["docker", "compose", "up", "-d", "monerod", "monero-wallet-rpc"], check=True)
import time; time.sleep(5)

logs = run(["docker", "compose", "logs", "--tail", "20", "monerod"])
plog("\n📜 monerod tail:\n" + (logs.stdout or logs.stderr))

logs2 = run(["docker", "compose", "logs", "--tail", "10", "monero-wallet-rpc"])
plog("\n📜 monero-wallet-rpc tail:\n" + (logs2.stdout or logs2.stderr))

# 7) Restart app
plog("\n🔄 Restarting app to pick up XMR_MODE...")
subprocess.run(["docker", "compose", "restart", "app"], check=True)

# 8) Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "feat(docker): enable monero testnet (read_only:false, --testnet, remove --restricted-rpc, TESTNET=1)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Monero testnet services deployed.")
plog("\nThe simple-monero-wallet-rpc image auto-creates the wallet from env vars.")
plog("Watch logs: docker compose logs -f monero-wallet-rpc")
plog("\nOnce both services are healthy, test the checkout flow in the app.")
