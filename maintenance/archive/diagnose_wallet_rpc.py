#!/usr/bin/env python3
import subprocess, sys, os

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

plog("\n" + "="*70)
plog("🔍 DIAGNOSTIC: monero-wallet-rpc status")
plog("="*70)

# 1. Check if container is running or crash-looping
ps = run(["docker", "compose", "ps", "monero-wallet-rpc"])
plog("\n📊 Container status:")
plog(ps.stdout)

# 2. Get the last 50 lines of logs
logs = run(["docker", "compose", "logs", "--tail", "50", "monero-wallet-rpc"])
plog("\n📜 monero-wallet-rpc logs (last 50 lines):")
plog("="*70)
plog(logs.stdout or logs.stderr)
plog("="*70)

# 3. Check monerod status
ps2 = run(["docker", "compose", "ps", "monerod"])
plog("\n📊 monerod status:")
plog(ps2.stdout)

logs2 = run(["docker", "compose", "logs", "--tail", "20", "monerod"])
plog("\n📜 monerod logs (last 20 lines):")
plog(logs2.stdout or logs2.stderr)

# 4. Show the exact compose block
plog("\n📋 Current wallet-rpc compose block:")
compose = run(["grep", "-A", "40", "monero-wallet-rpc:", "docker-compose.yml"])
plog(compose.stdout)

# 5. Check if the wallet files exist
plog("\n📁 Wallet files in /mnt/secure_monero/wallet/:")
if os.path.exists("/mnt/secure_monero/wallet"):
    for f in os.listdir("/mnt/secure_monero/wallet"):
        fpath = os.path.join("/mnt/secure_monero/wallet", f)
        size = os.path.getsize(fpath) if os.path.isfile(fpath) else "dir"
        plog(f"  {f} ({size})")
else:
    plog("  (directory does not exist)")

plog("\n" + "="*70)
plog("📋 DIAGNOSIS:")
body = logs.stdout or logs.stderr
if "error" in body.lower() or "exception" in body.lower():
    plog("❌ wallet-rpc is crashing. Check the error above.")
elif "Binding on" in body or "Run server thread" in body:
    plog("✅ wallet-rpc is running and bound.")
    plog("   The empty curl responses suggest a network/timing issue.")
elif body.strip() == "":
    plog("⚠️  Logs are empty. Container may have just started.")
    plog("   Wait 10 seconds and run this script again.")
else:
    plog("⚠️  Unclear state. Check logs above for clues.")
plog("="*70)
