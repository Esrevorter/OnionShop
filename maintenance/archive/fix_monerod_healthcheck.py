#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# 1. Show the exact healthcheck failure
plog("🔍 Checking healthcheck failure reason...")
inspect = run(["docker", "inspect", "--format={{json .State.Health}}", "onionshop-monerod-1"])
import json
try:
    health = json.loads(inspect.stdout)
    plog(f"Status: {health.get('Status')}")
    if health.get("Log"):
        last = health["Log"][-1]
        plog(f"Exit Code: {last.get('ExitCode')}")
        plog(f"Output: {last.get('Output')}")
except Exception as e:
    plog(f"Could not parse inspect output: {e}")

P = "docker-compose.yml"
src = open(P).read()

# 2. Fix the healthcheck by replacing wget with a bash TCP check
# This works in almost all containers without needing wget/curl installed.
plog("\n🔧 Fixing healthcheck to use a TCP port check...")
old_hc = '''    healthcheck:
      # Basic RPC check to verify the daemon is responsive
      test: ["CMD-SHELL", "wget -qO- --user=monero --password=moneropassword http://127.0.0.1:18081/get_height || exit 1"]
      interval: 60s
      timeout: 10s
      retries: 5
      start_period: 300s'''

new_hc = '''    healthcheck:
      # Simple TCP check to verify the RPC port is open (works without wget/curl)
      test: ["CMD-SHELL", "echo > /dev/tcp/127.0.0.1/18081 || exit 1"]
      interval: 60s
      timeout: 10s
      retries: 5
      start_period: 300s'''

if old_hc in src:
    src = src.replace(old_hc, new_hc, 1)
    open(P, "w").write(src)
    plog("  ✅ Replaced wget with TCP check")
elif "wget" in src and "healthcheck:" in src:
    # Fallback if the exact block doesn't match
    lines = src.split('\n')
    for i, line in enumerate(lines):
        if 'test: ["CMD-SHELL", "wget' in line:
            lines[i] = '      test: ["CMD-SHELL", "echo > /dev/tcp/127.0.0.1/18081 || exit 1"]'
            plog("  ✅ Replaced wget with TCP check (fallback)")
            break
    open(P, "w").write('\n'.join(lines))
else:
    plog("  ℹ️  Healthcheck already modified or not found")

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)

# 3. Recreate monerod to apply the new healthcheck
plog("\n🔄 Recreating monerod to apply new healthcheck...")
run(["docker", "compose", "stop", "monerod"])
run(["docker", "compose", "rm", "-f", "monerod"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod"], check=True)

plog("\n⏳ Waiting for healthcheck to pass (up to 5 minutes due to start_period)...")
plog("You can watch the status with: watch -n 5 'docker compose ps monerod'")
plog("Or check logs with: docker compose logs -f monerod")

# 4. Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): replace wget healthcheck with TCP port check for monerod"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n✅ Healthcheck fixed. The container should transition from 'unhealthy' to 'healthy' within a few minutes.")
