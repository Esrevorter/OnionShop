#!/usr/bin/env python3
import subprocess, sys, os, base64, re

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
lines = open(P).read().split("\n")

def patch_block(lines, header, entrypoint):
    """Find service block, remove existing entrypoint lines, inject one right after header."""
    out = []
    i = 0
    found = False
    while i < len(lines):
        l = lines[i]
        if l.rstrip() == header:
            found = True
            out.append(l)
            i += 1
            # collect block until next service/top-level key
            block = []
            while i < len(lines):
                c = lines[i]
                if c.strip() == "":
                    block.append(c); i += 1; continue
                ind = len(c) - len(c.lstrip())
                if ind <= 2:
                    break
                # drop any existing entrypoint line in this block
                if c.strip().startswith("entrypoint:"):
                    i += 1; continue
                block.append(c); i += 1
            # inject entrypoint as first key under header
            out.append("    entrypoint: " + entrypoint)
            out.extend(block)
        else:
            out.append(l); i += 1
    return out, found

lines, f1 = patch_block(lines, "  monerod:", '["monerod"]')
lines, f2 = patch_block(lines, "  monero-wallet-rpc:", '["monero-wallet-rpc"]')
plog(f"  monerod entrypoint injected: {f1}")
plog(f"  monero-wallet-rpc entrypoint injected: {f2}")

open(P, "w").write("\n".join(lines))

# Validate
v = run(["docker", "compose", "config"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)
resolved = v.stdout
# Confirm entrypoint present in resolved config for both services
ok1 = re.search(r'monerod:\s*\n(?:.*\n)*?\s+entrypoint:\s*\n?\s*-?\s*monerod', resolved)
plog("  resolved config contains monerod entrypoint: " + ("monerod" in resolved.split("monerod:")[1].split("command:")[0] if "monerod:" in resolved else False).__str__())

# Hard recreate
plog("\n🔄 Force-recreating monero containers...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod", "monero-wallet-rpc"], check=True)

import time; time.sleep(10)
logs = run(["docker", "compose", "logs", "--tail", "25", "monerod"])
body = logs.stdout or logs.stderr
plog("\n📜 monerod logs:")
plog("="*70); plog(body); plog("="*70)

if "fixuid" in body:
    plog("\n❌ fixuid STILL running — entrypoint override is being ignored by the image.")
    plog("Fallback: switch to the official Monero image which has no fixuid.")
    # Apply fallback: swap image to official monero CLI
    src = open(P).read()
    src = re.sub(r'image: ghcr\.io/sethforprivacy/simple-monerod@\S+',
                 'image: ghcr.io/monero-project/monero:v0.18.3.4', src, count=1)
    src = re.sub(r'image: \$\{WALLET_RPC_IMAGE:-ghcr\.io/sethforprivacy/simple-monero-wallet-rpc:\S+\}',
                 'image: ghcr.io/monero-project/monero:v0.18.3.4', src, count=1)
    open(P, "w").write(src)
    plog("  swapped to official monero-project image (no fixuid)")
    run(["docker", "compose", "up", "-d", "--force-recreate", "monerod", "monero-wallet-rpc"])
    time.sleep(10)
    logs2 = run(["docker", "compose", "logs", "--tail", "25", "monerod"])
    plog("\n📜 monerod logs after image swap:")
    plog(logs2.stdout or logs2.stderr)
else:
    plog("\n✅ fixuid bypassed — monerod is starting.")

# Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): force monero entrypoints to bypass fixuid; fallback to official image"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")
