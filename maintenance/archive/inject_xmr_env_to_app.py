#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# 1) Inject XMR variables into the app service's environment block
plog("🔧 Injecting XMR variables into app service...")
anchor = "      - APP_ENV=production\n"
new_vars = """      - XMR_MODE=${XMR_MODE:-mock}
      - XMR_WALLET_RPC_URL=${XMR_WALLET_RPC_URL:-http://monero-wallet-rpc:18083/json_rpc}
      - XMR_WALLET_RPC_USER=${XMR_WALLET_RPC_USER:-}
      - XMR_WALLET_RPC_PASSWORD=${XMR_WALLET_RPC_PASSWORD:-}
      - XMR_CONFIRMATIONS_REQUIRED=${XMR_CONFIRMATIONS_REQUIRED:-3}
"""

if "XMR_MODE" not in src and anchor in src:
    src = src.replace(anchor, anchor + new_vars, 1)
    open(P, "w").write(src)
    plog("  ✅ Injected XMR variables into app service")
else:
    plog("  ℹ️  XMR variables already present or anchor not found")

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)

# 2) Recreate app container (restart is not enough to apply new env vars)
plog("\n🔄 Recreating app container to apply new environment...")
run(["docker", "compose", "stop", "app"])
run(["docker", "compose", "rm", "-f", "app"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "app"], check=True)

plog("\n⏳ Waiting 5 seconds for app to start...")
time.sleep(5)

logs = run(["docker", "compose", "logs", "--tail", "15", "app"])
body = logs.stdout or logs.stderr
plog("\n📜 App logs:")
plog("=" * 60)
plog(body)
plog("=" * 60)

if "xmr: using RPC provider" in body or "xmr: starting payment poller" in body:
    plog("\n🎉 SUCCESS: Real testnet RPC provider and poller are active!")
    plog("\nThe app is now actively listening to monero-wallet-rpc.")
    plog("When a checkout creates an order, the poller will check for payments every 30s.")
elif "mock provider" in body:
    plog("\n⚠️  Still using mock. Check your .env file to ensure XMR_MODE=rpc is set.")
else:
    plog("\n⚠️  Check logs above for any errors.")

# 3) Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "feat(docker): inject XMR_MODE and RPC env vars into app service"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")
