#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
def ind(l): return len(l) - len(l.lstrip())

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
HOST_W = "/mnt/secure_monero/wallet"          # host view
CONT_W = "/home/monero/wallet_data"           # container view (mount target)

# ---- 1) show current block, then replace it wholesale ----
plog("📋 Current wallet-rpc block:")
plog(run(["grep", "-A", "12", "  monero-wallet-rpc:", P]).stdout)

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
            "      - --regtest",
            "      - --daemon-address=http://monerod:18081",
            f"      - --wallet-dir={CONT_W}",      # dir mode ONLY: boots empty, allows create_wallet
            "      - --rpc-bind-ip=0.0.0.0",
            "      - --rpc-bind-port=18083",
            "      - --disable-rpc-login",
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
            f"      - {HOST_W}:{CONT_W}",
            "    restart: unless-stopped",
        ]
        plog("  ✅ wallet-rpc block rewritten (wallet-dir mode only)")
    else:
        out.append(lines[i]); i += 1
open(P, "w").write("\n".join(out))

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)
plog("  ✅ compose validates")

# ---- 2) host dir sanity ----
os.makedirs(HOST_W, exist_ok=True)
run(["sudo", "chown", "-R", "1000:1000", HOST_W])
plog(f"  ✅ {HOST_W} exists, owned by uid 1000")

run(["docker", "compose", "stop", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)

# ---- 3) readiness poll ----
NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def rpc(url, m, p, tries=20, wait=3):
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

plog("\n⏳ Waiting for wallet-rpc readiness (up to 60s)...")
if rpc(W, "get_version", {}) is None:
    plog("❌ still unreachable; logs:"); plog(run(["docker", "compose", "logs", "--tail", "15", "monero-wallet-rpc"]).stdout); sys.exit(1)
plog("  ✅ responding")

# ---- 4) wallets, funding, escrow open ----
for wname in ["onionshop", "buyer"]:
    r = rpc(W, "create_wallet", {"filename": wname, "password": "testpass123", "language": "English"}, tries=3)
    if r and "error" in r and "already exists" not in r["error"].get("message", ""):
        plog(f"❌ {wname}: {r['error']}"); sys.exit(1)
    plog(f"  ✅ wallet {wname}")
rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
b = rpc(W, "get_address", {"account_index": 0})
gb = rpc(D, "generateblocks", {"amount_of_blocks": 70, "wallet_address": b["result"]["address"]}, tries=5)
if not gb or "result" not in gb: plog("❌ mining failed: " + str(gb)); sys.exit(1)
plog(f"  ⛏  buyer funded at height {gb['result']['height']}")
rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})

# ---- 5) prove persistence on /mnt ----
plog("\n📁 Files on host now:")
for f in sorted(os.listdir(HOST_W)):
    plog("   " + f)

# ---- 6) pay pending order if any ----
def psql(sql):
    return (run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
                 "-d", "onionshop", "-t", "-A", "-F", "|", "-c", sql]).stdout or "").strip()
row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if row:
    addr, pico, oid = row.split("|"); pico = int(pico)
    plog(f"\n💳 Paying order {oid[:8]}...")
    rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
    tr = rpc(W, "transfer", {"destinations": [{"amount": pico, "address": addr}]}, tries=3)
    if not tr or "error" in tr: plog("❌ transfer: " + str(tr)); sys.exit(1)
    plog("  tx: " + tr["result"]["tx_hash"])
    rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})
    mt = rpc(W, "get_address", {"account_index": 0})["result"]["address"]
    rpc(D, "generateblocks", {"amount_of_blocks": 3, "wallet_address": mt})
    for _ in range(25):
        time.sleep(3)
        if psql(f"SELECT status FROM orders WHERE id='{oid}';") == "in_escrow":
            plog(f"✅ CONFIRMED: order {oid[:8]} → in_escrow"); break
    else:
        plog("⚠️  pending; watch: docker compose logs -f app | grep xmr:")
else:
    plog("\nℹ️  no pending order — ready for a fresh checkout")

subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): wallet-rpc canonical block (wallet-dir mode only; no wallet-file crash-loop)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")
plog("\n✅ Done. Wallets live on /mnt/secure_monero/wallet; RPC in dir mode; provider self-heals opens.")
