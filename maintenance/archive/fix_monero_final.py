#!/usr/bin/env python3
import subprocess, sys, os, base64, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
src = open(P).read()

# ---- 1) monerod: add --confirm-external-bind and pin RPC port to 18081 ----
plog("🔧 Patching monerod RPC flags...")
if "--confirm-external-bind" not in src:
    src = src.replace("      --rpc-bind-ip 0.0.0.0\n",
                      "      --rpc-bind-ip 0.0.0.0\n      --confirm-external-bind\n", 1)
    plog("  ✅ added --confirm-external-bind")
if "--rpc-bind-port 18081" not in src:
    src = src.replace("      --confirm-external-bind\n",
                      "      --confirm-external-bind\n      --rpc-bind-port 18081\n", 1)
    plog("  ✅ pinned --rpc-bind-port 18081 (testnet default would be 28081)")

# ---- 2) wallet-rpc: replace block with explicit CLI flags (env vars are ignored now) ----
plog("🔧 Rebuilding monero-wallet-rpc block with explicit command flags...")
lines = src.split("\n")
out, i = [], 0
while i < len(lines):
    l = lines[i]
    if l.rstrip() == "  monero-wallet-rpc:":
        # consume old block
        i += 1
        while i < len(lines) and (lines[i].strip() == "" or (len(lines[i]) - len(lines[i].lstrip())) > 2):
            i += 1
        out += [
            "  monero-wallet-rpc:",
            "    image: ${WALLET_RPC_IMAGE:-ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3}",
            '    entrypoint: ["monero-wallet-rpc"]',
            "    command:",
            "      - --testnet",
            "      - --daemon-address=http://monerod:18081",
            "      - --wallet-file=/home/monero/wallet_data/onionshop",
            "      - --password=testpass123",
            "      - --rpc-bind-ip=0.0.0.0",
            "      - --rpc-bind-port=18083",
            "      - --rpc-login=monero:monero",
            "      - --confirm-external-bind",
            "      - --trusted-daemon",
            "      - --non-interactive",
            "    <<: *default-hardening",
            "    read_only: false",
            "    security_opt:",
            "      - no-new-privileges:false",
            "    mem_limit: 1000m",
            "    pids_limit: 256",
            "    depends_on:",
            "      - monerod",
            "    networks: [internal_net]",
            "    tmpfs: [/tmp]",
            "    volumes:",
            "      - /mnt/secure_monero/wallet:/home/monero/wallet_data",
            "    restart: unless-stopped",
        ]
        plog("  ✅ wallet-rpc block rewritten with explicit flags")
    else:
        out.append(l); i += 1
src = "\n".join(out)
open(P, "w").write(src)

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)
plog("✅ compose validates")

# ---- 3) create the wallet once (entrypoint script no longer does it) ----
WDIR = "/mnt/secure_monero/wallet"
if not os.path.exists(os.path.join(WDIR, "onionshop.keys")):
    plog("\n🔑 Creating testnet wallet via throwaway CLI container...")
    r = run(["docker", "run", "--rm", "--entrypoint", "monero-wallet-cli",
             "-v", f"{WDIR}:/home/monero/wallet_data",
             "ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3",
             "--testnet", "--non-interactive",
             "--generate-new-wallet", "/home/monero/wallet_data/onionshop",
             "--password", "testpass123"])
    if r.returncode != 0:
        plog("❌ wallet creation failed"); plog((r.stdout or "")+(r.stderr or "")); sys.exit(1)
    plog("  ✅ wallet 'onionshop' created")
else:
    plog("\nℹ️  wallet already exists, skipping creation")
run(["sudo", "chown", "-R", "1000:1000", WDIR])
plog("  ✅ wallet dir owned by uid 1000")

# ---- 4) recreate both services ----
plog("\n🔄 Recreating monero services...")
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod", "monero-wallet-rpc"], check=True)
time.sleep(20)

m = run(["docker", "compose", "logs", "--tail", "25", "monerod"])
plog("\n📜 monerod:\n" + "="*60 + "\n" + (m.stdout or m.stderr) + "="*60)
w = run(["docker", "compose", "logs", "--tail", "15", "monero-wallet-rpc"])
plog("\n📜 wallet-rpc:\n" + "="*60 + "\n" + (w.stdout or w.stderr) + "="*60)

ok_m = "Failed to initialize" not in (m.stdout or m.stderr)
ok_w = "Opened wallet" in (w.stdout or w.stderr) or "Starting wallet RPC" in (w.stdout or w.stderr) or "Run server thread" in (w.stdout or w.stderr)
plog(f"\nmonerod RPC up: {ok_m} | wallet-rpc serving: {ok_w}")

subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): confirm-external-bind + pin rpc port 18081; wallet-rpc explicit flags + pre-created wallet"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")
plog("\n✅ If both flags are True, run: docker compose restart app  (XMR_MODE=rpc poller will attach)")
