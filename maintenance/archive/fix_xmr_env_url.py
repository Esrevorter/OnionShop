#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- 1) rewrite the XMR block in .env canonically ----
plog("🔧 Rewriting XMR vars in .env (correct service name + port)...")
lines = open(".env").read().splitlines()
kept = [l for l in lines if not l.strip().startswith("XMR_")]
kept += [
    "XMR_MODE=rpc",
    "XMR_WALLET_RPC_URL=http://monero-wallet-rpc:18083/json_rpc",
    "XMR_WALLET_RPC_USER=",
    "XMR_WALLET_RPC_PASSWORD=",
    "XMR_WALLET_NAME=onionshop",
    "XMR_WALLET_PASSWORD=testpass123",
    "XMR_CONFIRMATIONS_REQUIRED=3",
]
open(".env", "w").write("\n".join(kept) + "\n")
plog("  ✅ .env XMR block rewritten")

# ---- 2) ensure .env is NOT tracked in git (secrets!) ----
tracked = run(["git", "ls-files", ".env"]).stdout.strip()
if tracked:
    plog("⚠️  .env is tracked in git — removing from index and ignoring...")
    run(["git", "rm", "--cached", ".env"])
    gi = open(".gitignore").read() if os.path.exists(".gitignore") else ""
    if ".env" not in gi.splitlines():
        open(".gitignore", "a").write("\n.env\n")
    plog("  ✅ .env untracked + gitignored")

# ---- 3) recreate app so the new env lands ----
plog("\n🔄 Recreating app with corrected env...")
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "app"], check=True)
import time; time.sleep(6)

env_check = run(["docker", "compose", "exec", "-T", "app", "sh", "-c", "echo $XMR_WALLET_RPC_URL"])
url = (env_check.stdout or "").strip()
plog("  app sees XMR_WALLET_RPC_URL=" + url)
if url != "http://monero-wallet-rpc:18083/json_rpc":
    plog("❌ env not applied"); sys.exit(1)

# ---- 4) live reachability test from inside the app network ----
NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
probe = run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
             "-H", "Content-Type: application/json",
             "-d", '{"jsonrpc":"2.0","id":"0","method":"get_address","params":{"account_index":0}}',
             "http://monero-wallet-rpc:18083/json_rpc"])
if "address" in probe.stdout:
    plog("  ✅ wallet-rpc reachable and wallet open")
else:
    plog("  ⚠️  probe response: " + probe.stdout[:200])

# ---- 5) commit only the gitignore change (never .env) ----
subprocess.run(["git", "add", ".gitignore"], check=True)
if tracked:
    subprocess.run(["git", "add", "-A", ".env"], check=False)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "chore: untrack .env (secrets); gitignore"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Env fixed. Retry /checkout — the subaddress should now generate.")
plog("Then: python3 regtest_pay_order.py   (pays + mines + waits for in_escrow)")
