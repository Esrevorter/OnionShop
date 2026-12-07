#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# Remove the invalid --disable-md5 flag that causes monerod to print help and exit
if "      --disable-md5\n" in src:
    src = src.replace("      --disable-md5\n", "")
    plog("✅ Removed invalid --disable-md5 flag")
else:
    plog("⚠️  --disable-md5 not found, checking other flags...")

open(P, "w").write(src)

# Validate
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid")
    plog((v.stdout or "") + (v.stderr or ""))
    sys.exit(1)
plog("✅ compose validates")

# Restart monerod
plog("\n🔄 Restarting monerod...")
run(["docker", "compose", "stop", "monerod"])
run(["docker", "compose", "rm", "-f", "monerod"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod"], check=True)

import time
plog("\n⏳ Waiting 10 seconds for monerod to start...")
time.sleep(10)

logs = run(["docker", "compose", "logs", "--tail", "40", "monerod"])
plog("\n📜 monerod logs (last 40 lines):")
plog("=" * 70)
plog(logs.stdout or logs.stderr)
plog("=" * 70)

# Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): remove invalid --disable-md5 flag from monerod command"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0:
        plog("❌ push")
        sys.exit(1)
    plog("✅ committed + pushed")

plog("\n✅ Done. Check if monerod is now syncing the blockchain.")
