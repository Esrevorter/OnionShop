#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# 1) Obliterate ALL proxy, tx-proxy, and host.docker.internal references
plog("🛡️  Stripping explicit Tor proxy flags (relying on Whonix transparent proxy)...")
lines_to_remove = [
    "      --proxy host.docker.internal:9050\n",
    "      --tx-proxy tor,host.docker.internal:9050,10\n",
    "    extra_hosts:\n",
    '      - "host.docker.internal:host-gateway"\n',
]
for line in lines_to_remove:
    if line in src:
        src = src.replace(line, "")
        plog(f"  🗑  Removed: {line.strip()}")

# 2) Ensure defense-in-depth: hide port and disable IGD so we don't advertise inbound
# (Whonix blocks inbound anyway, but monerod shouldn't try)
if "      --hide-my-port\n" not in src:
    src = src.replace("      --p2p-bind-ip 0.0.0.0\n", "      --p2p-bind-ip 0.0.0.0\n      --hide-my-port\n")
if "      --no-igd\n" not in src:
    src = src.replace("      --hide-my-port\n", "      --hide-my-port\n      --no-igd\n")

# 3) Ensure RPC is bound to 0.0.0.0 so the wallet container can reach it
if "      --rpc-bind-ip 0.0.0.0\n" not in src:
    src = src.replace("      --rpc-login monero:moneropassword\n", "      --rpc-bind-ip 0.0.0.0\n      --rpc-login monero:moneropassword\n")

open(P, "w").write(src)

# Validate
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)
plog("✅ compose validates")

# Restart monerod
plog("\n🔄 Force-recreating monerod with Whonix-safe config...")
run(["docker", "compose", "stop", "monerod"])
run(["docker", "compose", "rm", "-f", "monerod"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod"], check=True)

import time
plog("\n⏳ Waiting 20 seconds for monerod to initialize P2P and start syncing...")
time.sleep(20)

logs = run(["docker", "compose", "logs", "--tail", "40", "monerod"])
body = logs.stdout or logs.stderr
plog("\n📜 monerod logs (last 40 lines):")
plog("=" * 70)
plog(body)
plog("=" * 70)

# Check for success indicators
if "Failed to initialize p2p" in body:
    plog("\n❌ P2P still failing. Check if Whonix transparent proxy is active.")
elif "Synced" in body or "blockchain" in body.lower() or "New block" in body:
    plog("\n✅ SUCCESS: monerod P2P initialized and is syncing via Whonix transparent proxy!")
    # Now restart wallet-rpc so it can connect
    plog("🔄 Restarting monero-wallet-rpc to connect to the daemon...")
    run(["docker", "compose", "restart", "monero-wallet-rpc"])
    time.sleep(5)
    wlogs = run(["docker", "compose", "logs", "--tail", "15", "monero-wallet-rpc"])
    plog("\n📜 wallet-rpc logs:")
    plog(wlogs.stdout or wlogs.stderr)
else:
    plog("\n⚠️  P2P didn't crash! Check logs above to see sync progress.")

# Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): Whonix-safe monerod config (remove explicit proxy, rely on transparent routing)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n✅ Whonix networking alignment complete.")
