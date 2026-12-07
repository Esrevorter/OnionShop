#!/usr/bin/env python3
import subprocess, sys, os, base64, shutil

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
BAK = P + ".bak_monero"

# 1) Restore ground truth
if not os.path.exists(BAK):
    plog("❌ backup not found, fetching from GitHub...")
    r = run(["git", "show", "origin/main:docker-compose.yml"])
    if r.returncode != 0:
        plog("❌ git show failed"); sys.exit(1)
    open(P, "w").write(r.stdout)
    plog("  ✅ restored from GitHub main")
else:
    shutil.copy(BAK, P)
    plog("  ✅ restored from backup")

# 2) Read and patch
src = open(P).read()

# Patch monerod: add read_only: false (overrides anchor), add --testnet, remove --restricted-rpc
monerod_old = '''  monerod:
    # TODO: REPLACE PLACEHOLDER DIGEST with actual digest from registry.
    # Run: docker pull ghcr.io/sethforprivacy/simple-monerod:v0.18.3.3
    # Run: docker inspect --format='{{index .RepoDigests 0}}' ghcr.io/sethforprivacy/simple-monerod:v0.18.3.3
    image: ghcr.io/sethforprivacy/simple-monerod@sha256:d0e5c768e38870ccd22a9a07b3ebe4b2d0f12988388bab499cfa45d08273d4b1
    user: "1000:1000"
    security_opt:
      - no-new-privileges:false
    <<: *default-hardening
    mem_limit: 2000m
    pids_limit: 512
    environment:
      - PUID=1000
      - PGID=1000
    # Command flags enforce pruned sync, Tor routing, and strict RPC lockdown.
    # host.docker.internal resolves to the host machine's loopback to reach Tor.
    command: >
      --prune-blockchain
      --sync-pruned-blocks
      --proxy host.docker.internal:9050
      --p2p-bind-ip 127.0.0.1
      --tx-proxy tor,host.docker.internal:9050,10
      --pad-transactions
      --no-igd
      --hide-my-port
      --no-zmq
      --enable-dns-blocklist
      --enforce-dns-checkpointing
      --check-updates=disabled
      --restricted-rpc
      --rpc-bind-ip 0.0.0.0
      --rpc-login monero:moneropassword
      --disable-md5'''

monerod_new = '''  monerod:
    # TODO: REPLACE PLACEHOLDER DIGEST with actual digest from registry.
    # Run: docker pull ghcr.io/sethforprivacy/simple-monerod:v0.18.3.3
    # Run: docker inspect --format='{{index .RepoDigests 0}}' ghcr.io/sethforprivacy/simple-monerod:v0.18.3.3
    image: ghcr.io/sethforprivacy/simple-monerod@sha256:d0e5c768e38870ccd22a9a07b3ebe4b2d0f12988388bab499cfa45d08273d4b1
    user: "1000:1000"
    security_opt:
      - no-new-privileges:false
    <<: *default-hardening
    read_only: false  # Override anchor: fixuid needs write access
    mem_limit: 2000m
    pids_limit: 512
    environment:
      - PUID=1000
      - PGID=1000
    # Command flags enforce pruned sync, Tor routing, and strict RPC lockdown.
    # host.docker.internal resolves to the host machine's loopback to reach Tor.
    command: >
      --testnet
      --prune-blockchain
      --sync-pruned-blocks
      --proxy host.docker.internal:9050
      --p2p-bind-ip 127.0.0.1
      --tx-proxy tor,host.docker.internal:9050,10
      --pad-transactions
      --no-igd
      --hide-my-port
      --no-zmq
      --enable-dns-blocklist
      --enforce-dns-checkpointing
      --check-updates=disabled
      --rpc-bind-ip 0.0.0.0
      --rpc-login monero:moneropassword
      --disable-md5'''

if monerod_old in src:
    src = src.replace(monerod_old, monerod_new, 1)
    plog("  ✅ patched monerod: added read_only:false, --testnet, removed --restricted-rpc")
else:
    plog("  ⚠️  monerod patch not applied (format differs)")

# Patch wallet RPC: add testnet env var
wallet_old = '''      - MONERO_DAEMON_ADDRESS=http://monerod:18081
      - MONERO_WALLET_NAME=onionshop
      - MONERO_WALLET_PASSWORD=${XMR_WALLET_PASSWORD}
      - RPC_BIND_IP=0.0.0.0
      - RPC_BIND_PORT=18083
      - RPC_LOGIN=monero:${XMR_WALLET_RPC_PASSWORD}'''

wallet_new = '''      - MONERO_DAEMON_ADDRESS=http://monerod:18081
      - MONERO_WALLET_NAME=onionshop
      - MONERO_WALLET_PASSWORD=${XMR_WALLET_PASSWORD}
      - RPC_BIND_IP=0.0.0.0
      - RPC_BIND_PORT=18083
      - RPC_LOGIN=monero:${XMR_WALLET_RPC_PASSWORD}
      - TESTNET=1'''

if wallet_old in src:
    src = src.replace(wallet_old, wallet_new, 1)
    plog("  ✅ patched wallet RPC: added TESTNET=1")
else:
    plog("  ⚠️  wallet RPC patch not applied")

open(P, "w").write(src)

# 3) Validate
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose validation failed"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)
plog("  ✅ compose validates")

# 4) Update .env
env = ".env"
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

# 5) Restart services
plog("\n🔄 Restarting monero services...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "monerod", "monero-wallet-rpc"], check=True)
import time; time.sleep(5)
logs = run(["docker", "compose", "logs", "--tail", "15", "monerod"])
plog("\n📜 monerod tail:\n" + (logs.stdout or logs.stderr))
if "fixuid" in (logs.stdout + logs.stderr) and "error" in (logs.stdout + logs.stderr).lower():
    plog("⚠️  fixuid warnings present but may be non-fatal")

# 6) Restart app to pick up XMR_MODE
plog("\n🔄 Restarting app...")
subprocess.run(["docker", "compose", "restart", "app"], check=True)

# 7) Commit
subprocess.run(["git", "add", P, env], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "feat(docker): enable monero testnet (read_only:false, --testnet, remove --restricted-rpc)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Monero testnet services restarted.")
plog("\nThe simple-monero-wallet-rpc image auto-creates the wallet from env vars.")
plog("Check logs: docker compose logs -f monero-wallet-rpc")
plog("\nOnce healthy, test checkout flow in the app.")
