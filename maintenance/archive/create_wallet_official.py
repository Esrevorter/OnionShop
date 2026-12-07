#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

WDIR = "/mnt/secure_monero/wallet"

# 1) Create wallet using the OFFICIAL Monero CLI image from Docker Hub
if os.path.exists(os.path.join(WDIR, "onionshop.keys")):
    plog("ℹ️  wallet already exists, skipping creation")
else:
    plog("\n🔑 Pulling official Monero CLI image...")
    img = "monero-project/monero:v0.18.3.4"
    p = subprocess.run(["docker", "pull", img])
    if p.returncode != 0:
        plog("❌ pull failed"); sys.exit(1)
    plog("  ✅ pulled " + img)
    
    plog("\n🔑 Generating testnet wallet...")
    r = run(["docker", "run", "--rm",
             "-v", f"{WDIR}:/home/monero/.bitmonero",
             img,
             "monero-wallet-cli",
             "--testnet", "--non-interactive",
             "--generate-new-wallet", "/home/monero/.bitmonero/onionshop",
             "--password", "testpass123"])
    if r.returncode != 0:
        plog("❌ wallet creation failed")
        plog((r.stdout or "") + (r.stderr or ""))
        sys.exit(1)
    plog("  ✅ wallet created")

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
    
    # 4) Get the wallet address for funding
    plog("\n📋 Your testnet wallet address:")
    addr_file = os.path.join(WDIR, "onionshop.address.txt")
    if os.path.exists(addr_file):
        with open(addr_file) as f:
            addr = f.read().strip()
        plog(f"   {addr}")
        plog("\n💰 Send testnet XMR to this address from a faucet:")
        plog("   https://www.getmonero.org/community/testnet/")
    else:
        plog("  ⚠️  address file not found at " + addr_file)
else:
    plog("\n❌ wallet-rpc still not serving — paste full logs")
    sys.exit(1)

# 5) Commit the compose changes from the previous step
subprocess.run(["git", "add", "docker-compose.yml"], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): confirm-external-bind + pin rpc port 18081; wallet-rpc explicit flags"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n🚀 Final step: docker compose restart app   (XMR_MODE=rpc poller attaches)")
plog("Then watch:  docker compose logs -f app | grep xmr:")
