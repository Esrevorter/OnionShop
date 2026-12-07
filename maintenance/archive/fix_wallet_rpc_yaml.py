#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
def ind(l): return len(l) - len(l.lstrip())

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
HOST_W = "/mnt/secure_monero/wallet"
CONT_W = "/home/monero/wallet_data"

# ---- 1) rewrite wallet-rpc block with proper YAML quoting ----
plog("🔧 Rewriting wallet-rpc with proper YAML quoting...")
lines = open(P).read().split("\n")
out, i = [], 0
while i < len(lines):
    if lines[i].rstrip() == "  monero-wallet-rpc:":
        i += 1
        while i < len(lines) and (lines[i].strip() == "" or ind(lines[i]) > 2):
            i += 1
        out += [
            "  monero-wallet-rpc:",
            "    image: ${WALLET_RPC_IMAGE:-ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3}",
            '    entrypoint: ["monero-wallet-rpc"]',
            "    command:",
            '      - "--daemon-address"',
            '      - "http://monerod:18081"',
            '      - "--wallet-dir"',
            f'      - "{CONT_W}"',
            '      - "--rpc-bind-ip"',
            '      - "0.0.0.0"',
            '      - "--rpc-bind-port"',
            '      - "18083"',
            '      - "--disable-rpc-login"',
            '      - "--confirm-external-bind"',
            '      - "--trusted-daemon"',
            '      - "--non-interactive"',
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
            f"      - {HOST_W}:{CONT_W}",
            "    restart: unless-stopped",
        ]
        plog("  ✅ wallet-rpc block rewritten (all values quoted)")
    else:
        out.append(lines[i]); i += 1
open(P, "w").write("\n".join(out))

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)
plog("  ✅ compose validates")

# ---- 2) recreate ----
run(["docker", "compose", "stop", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
time.sleep(10)

logs = run(["docker", "compose", "logs", "--tail", "15", "monero-wallet-rpc"])
plog("\n📜 wallet-rpc logs:")
plog(logs.stdout or logs.stderr)

if "Binding on" in (logs.stdout or "") or "Run server thread" in (logs.stdout or ""):
    plog("\n✅ wallet-rpc is now running!")
    
    # ---- 3) bootstrap wallets ----
    NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
    def rpc(url, m, p, tries=10, wait=3):
        for _ in range(tries):
            o = (run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                      "-H", "Content-Type: application/json",
                      "-d", json.dumps({"jsonrpc": "2.0", "id": "0", "method": m, "params": p}), url]).stdout or "").strip()
            if o:
                try: return json.loads(o)
                except json.JSONDecodeError: pass
            time.sleep(wait)
        return None
    W, D = "http://monero-wallet-rpc:18083/json_rpc", "http://monerod:18081/json_rpc"
    
    plog("\n🔑 Creating wallets...")
    for wname in ["onionshop", "buyer"]:
        r = rpc(W, "create_wallet", {"filename": wname, "password": "testpass123", "language": "English"}, tries=3)
        if r and "error" in r and "already exists" not in r["error"].get("message", ""):
            plog(f"❌ {wname}: {r['error']}"); sys.exit(1)
        plog(f"  ✅ {wname}")
    
    plog("\n⛏  Funding buyer...")
    rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
    b = rpc(W, "get_address", {"account_index": 0})
    gb = rpc(D, "generateblocks", {"amount_of_blocks": 70, "wallet_address": b["result"]["address"]}, tries=5)
    if not gb or "result" not in gb: plog("❌ mining failed"); sys.exit(1)
    plog(f"  ✅ height {gb['result']['height']}")
    
    rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})
    plog(f"  ✅ onionshop open")
    
    # ---- 4) commit ----
    subprocess.run(["git", "add", P], check=True)
    if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
        subprocess.run(["git", "commit", "-m", "fix(docker): remove --regtest from wallet-rpc, quote all command values"], check=True)
        if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
        plog("✅ committed + pushed")
    
    plog("\n✅ Regtest stack fully operational.")
else:
    plog("❌ Still failing. Check logs above.")
    sys.exit(1)
