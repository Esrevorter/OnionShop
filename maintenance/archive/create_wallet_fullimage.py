#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

WDIR = "/mnt/secure_monero/wallet"

# 1) Create wallet using the FULL monero CLI image (has monero-wallet-cli)
if os.path.exists(os.path.join(WDIR, "onionshop.keys")):
    plog("ℹ️  wallet already exists, skipping creation")
else:
    created = False
    for tag in ["v0.18.3.4", "latest"]:
        img = f"ghcr.io/sethforprivacy/simple-monero:{tag}"
        plog(f"\n🔑 Trying wallet generation with {img} ...")
        r = run(["docker", "run", "--rm", "--entrypoint", "monero-wallet-cli",
                 "-v", f"{WDIR}:/home/monero/wallet_data",
                 img,
                 "--testnet", "--non-interactive",
                 "--generate-new-wallet", "/home/monero/wallet_data/onionshop",
                 "--password", "testpass123"])
        if r.returncode == 0:
            plog("  ✅ wallet created with " + img)
            created = True
            break
        else:
            plog("  ⚠️  failed: " + ((r.stdout or "") + (r.stderr or "")).strip()[:300])
    if not created:
        plog("❌ could not create wallet with any image"); sys.exit(1)

# 2) Ownership so the unprivileged RPC process (uid 1000) can open it
run(["sudo", "chown", "-R", "1000:1000", WDIR])
run(["sudo", "chmod", "-R", "u+rw", WDIR])
plog("  ✅ wallet dir owned by uid 1000")

# 3) Recreate wallet-rpc so it opens the new wallet file
plog("\n🔄 Recreating monero-wallet-rpc...")
run(["docker", "compose", "stop", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
time.sleep(12)

w = run(["docker", "compose", "logs", "--tail", "20", "monero-wallet-rpc"])
body = w.stdout or w.stderr
plog("\n📜 wallet-rpc logs:\n" + "="*60 + "\n" + body + "="*60)

serving = any(k in body for k in ("Run server thread", "Starting wallet RPC", "Opened wallet", "Binding on"))
if serving:
    plog("\n✅ wallet-rpc is serving on 18083")
else:
    plog("\n❌ wallet-rpc still not serving — paste full logs")
    sys.exit(1)

# 4) Commit the compose changes from the previous step (they were left uncommitted)
subprocess.run(["git", "add", "docker-compose.yml"], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): confirm-external-bind + pin rpc port 18081; wallet-rpc explicit flags"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n🚀 Final step: docker compose restart app   (XMR_MODE=rpc poller attaches)")
plog("Then watch:  docker compose logs -f app | grep xmr:")
