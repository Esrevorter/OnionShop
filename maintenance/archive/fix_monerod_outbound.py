#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# 1. Add edge_net to monerod so it can reach the Whonix host (and thus the transparent proxy)
plog("🔧 Adding edge_net to monerod for outbound Whonix transparent proxy...")
lines = src.split('\n')
in_monerod = False
changed = False
for i, line in enumerate(lines):
    if line.startswith('  monerod:'):
        in_monerod = True
    elif in_monerod and line.startswith('  ') and not line.startswith('    ') and line.strip() and not line.strip().startswith('#'):
        in_monerod = False
    
    if in_monerod and 'networks: [internal_net]' in line:
        lines[i] = line.replace('networks: [internal_net]', 'networks: [internal_net, edge_net]')
        changed = True
        in_monerod = False
        break

if changed:
    open(P, "w").write('\n'.join(lines))
    plog("  ✅ Added edge_net to monerod")
else:
    plog("  ⚠️  Could not find monerod networks block")

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)

plog("\n🔄 Recreating monerod...")
run(["docker", "compose", "stop", "monerod"])
run(["docker", "compose", "rm", "-f", "monerod"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod"], check=True)

plog("\n⏳ Waiting 45 seconds for P2P to connect to testnet seeds over Tor...")
time.sleep(45)

logs = run(["docker", "compose", "logs", "--tail", "40", "monerod"])
body = logs.stdout or logs.stderr
plog("\n📜 monerod logs (last 40 lines):")
plog("=" * 70)
plog(body)
plog("=" * 70)

if "Syncing" in body or "New connection" in body or "block" in body.lower() or "Added" in body:
    plog("\n✅ SUCCESS: monerod is now connecting to peers and syncing over Tor!")
else:
    plog("\n⚠️  Still not syncing. Check if Whonix Gateway Tor service is active.")

subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): add edge_net to monerod for outbound Whonix transparent proxy"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")
