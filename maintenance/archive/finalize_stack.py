#!/usr/bin/env python3
import subprocess, sys, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
W = "http://monero-wallet-rpc:18083/json_rpc"
def jrpc(m, p, tries=6, wait=3):
    for _ in range(tries):
        o = (run(["docker","run","--rm","--network",NET,"curlimages/curl","-s","--max-time","60",
                  "-X","POST","-H","Content-Type: application/json",
                  "-d",json.dumps({"jsonrpc":"2.0","id":"0","method":m,"params":p}),W]).stdout or "").strip()
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None

# ---- refresh + true balances ----
plog("🔄 Refreshing wallets and reading true balances...")
for wn in ["buyer", "onionshop"]:
    jrpc("open_wallet", {"filename": wn, "password": "testpass123"})
    jrpc("refresh", {})
    b = jrpc("get_balance", {"account_index": 0})
    if b and "result" in b:
        r = b["result"]
        plog(f"  {wn}: unlocked={r['unlocked_balance']/1e12:.4f} XMR  total={r['balance']/1e12:.4f} XMR")
jrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})

# ---- commit ONLY compose (helpers are gitignored local tools) ----
plog("\n📦 Commit docker-compose.yml only...")
subprocess.run(["git", "add", "docker-compose.yml"], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): private testnet (offline+fixed-difficulty) + matched wallet-rpc 0.18.3.4"], check=True)
    pr = run(["git"] + GIT_AUTH + ["push"])
    if pr.returncode != 0: plog("❌ push: " + (pr.stderr or "")[:200]); sys.exit(1)
    run(["git"] + GIT_AUTH + ["fetch", "origin"])
    ok = run(["git","rev-parse","HEAD"]).stdout.strip() == run(["git","rev-parse","origin/main"]).stdout.strip()
    plog("  ✅ pushed + VERIFIED origin/main == HEAD" if ok else "  ❌ divergence")
else:
    plog("  ℹ️  compose already committed")

plog("\n✅ Stack finalized. Local helper .py tools stay untracked (gitignored).")
plog("Next: create a checkout in the UI, then run: python3 regtest_pay_order.py")
plog("      (or --fee for the vendor registration fee).")
