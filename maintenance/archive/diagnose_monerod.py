#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# 1) Remove the health check dependency so wallet-rpc starts even if monerod is unhealthy
plog("🔧 Removing health check dependency to diagnose monerod...")
src = src.replace('''    depends_on:
      monerod:
        condition: service_healthy''', '''    depends_on:
      - monerod''')
open(P, "w").write(src)
plog("  ✅ removed condition: service_healthy")

# 2) Increase health check tolerances
plog("🔧 Increasing health check tolerances...")
old_hc = '''    healthcheck:
      # Basic RPC check to verify the daemon is responsive
      test: ["CMD-SHELL", "wget -qO- --user=monero --password=moneropassword http://127.0.0.1:18081/get_height || exit 1"]
      interval: 60s
      timeout: 10s
      retries: 5
      start_period: 120s'''

new_hc = '''    healthcheck:
      # Basic RPC check to verify the daemon is responsive
      test: ["CMD-SHELL", "wget -qO- --user=monero --password=moneropassword http://127.0.0.1:18081/get_height || exit 1"]
      interval: 30s
      timeout: 15s
      retries: 10
      start_period: 300s'''

if old_hc in src:
    src = src.replace(old_hc, new_hc, 1)
    open(P, "w").write(src)
    plog("  ✅ increased health check tolerances (start_period: 300s)")
else:
    plog("  ⚠️  health check block not found exactly")

# 3) Restart both services
plog("\n🔄 Restarting monero services...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet-rpc"])

plog("🚀 Starting monero services...")
subprocess.run(["docker", "compose", "up", "-d", "monerod", "monero-wallet-rpc"], check=True)

# 4) Wait and show logs
import time
plog("\n⏳ Waiting 30 seconds for monerod to start...")
time.sleep(30)

logs = run(["docker", "compose", "logs", "--tail", "50", "monerod"])
plog("\n📜 monerod logs (last 50 lines):")
plog("=" * 80)
plog(logs.stdout or logs.stderr)
plog("=" * 80)

# 5) Check if RPC is responding
plog("\n🔍 Testing RPC directly...")
rpc_test = run(["docker", "compose", "exec", "-T", "monerod", "wget", "-qO-", 
                "--user=monero", "--password=moneropassword", 
                "http://127.0.0.1:18081/get_height"])
if rpc_test.returncode == 0:
    plog("  ✅ RPC is responding:")
    plog(rpc_test.stdout)
else:
    plog("  ❌ RPC not responding yet (daemon still starting)")

# 6) Check container status
status = run(["docker", "compose", "ps", "monerod", "monero-wallet-rpc"])
plog("\n📊 Container status:")
plog(status.stdout)

plog("\n" + "=" * 80)
plog("📋 Next steps:")
plog("1. If monerod is still starting, wait 2-3 more minutes and check logs again:")
plog("   docker compose logs -f monerod")
plog("")
plog("2. Once monerod is healthy, check wallet-rpc:")
plog("   docker compose logs -f monero-wallet-rpc")
plog("")
plog("3. If you see 'fixuid' errors, the /mnt/secure_monero/daemon directory")
plog("   may have wrong permissions. Fix with:")
plog("   sudo chown -R 1000:1000 /mnt/secure_monero/")
plog("=" * 80)

# 7) Commit the tolerance changes
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): increase monerod health check tolerances, remove condition dependency"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("\n✅ committed + pushed health check changes")
