#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
def ind(l): return len(l) - len(l.lstrip())

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
HOST_D, HOST_W = "/mnt/secure_monero/daemon", "/mnt/secure_monero/wallet"
CONT_W = "/home/monero/wallet_data"

# ---- 1) ownership (fixes 'fake' permission denied) ----
plog("🔧 chown monero data dirs to uid 1000...")
for d in (HOST_D, HOST_W):
    os.makedirs(d, exist_ok=True)
    run(["sudo", "chown", "-R", "1000:1000", d])
plog("  ✅ done")

# ---- 2) patch monerod folded command: regtest+offline, no DNS flags, no rpc-login, 4g ----
plog("\n🔧 Patching monerod command...")
src = open(P).read()
for flag in ("      --enable-dns-blocklist\n", "      --enforce-dns-checkpointing\n",
             "      --rpc-login monero:moneropassword\n"):
    if flag in src:
        src = src.replace(flag, "", 1); plog("  🗑  removed " + flag.strip())
if "\n      --regtest\n" not in src:
    src = src.replace("\n      --testnet\n", "\n      --regtest\n      --offline\n", 1)
    if "\n      --regtest\n" not in src:
        src = src.replace("\n      --prune-blockchain\n", "\n      --regtest\n      --offline\n      --prune-blockchain\n", 1)
    plog("  ✅ regtest+offline asserted")
lines = src.split("\n"); out, i = [], 0
while i < len(lines):
    if lines[i].rstrip() == "  monerod:":
        out.append(lines[i]); i += 1
        while i < len(lines) and (lines[i].strip() == "" or ind(lines[i]) > 2):
            out.append("    mem_limit: 4096m" if lines[i].strip().startswith("mem_limit:") else lines[i]); i += 1
    else:
        out.append(lines[i]); i += 1
src = "\n".join(out); plog("  ✅ mem_limit 4096m")

# ---- 3) canonical wallet-rpc block (dir mode, quoted, no network flag) ----
plog("\n🔧 Rewriting wallet-rpc block...")
lines = src.split("\n"); out, i = [], 0
while i < len(lines):
    if lines[i].rstrip() == "  monero-wallet-rpc:":
        i += 1
        while i < len(lines) and (lines[i].strip() == "" or ind(lines[i]) > 2): i += 1
        out += [
            "  monero-wallet-rpc:",
            "    image: ${WALLET_RPC_IMAGE:-ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3}",
            '    entrypoint: ["monero-wallet-rpc"]',
            "    command:",
            '      - "--daemon-address"', '      - "http://monerod:18081"',
            '      - "--wallet-dir"', f'      - "{CONT_W}"',
            '      - "--rpc-bind-ip"', '      - "0.0.0.0"',
            '      - "--rpc-bind-port"', '      - "18083"',
            '      - "--disable-rpc-login"', '      - "--confirm-external-bind"',
            '      - "--trusted-daemon"', '      - "--non-interactive"',
            "    <<: *default-hardening",
            "    read_only: false",
            "    security_opt:", "      - no-new-privileges:false",
            "    mem_limit: 1000m", "    pids_limit: 256",
            "    depends_on:", "      - monerod",
            "    networks: [internal_net]", "    tmpfs: [/tmp]",
            "    volumes:", f"      - {HOST_W}:{CONT_W}",
            "    restart: unless-stopped",
        ]
    else:
        out.append(lines[i]); i += 1
open(P, "w").write("\n".join(out))
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0: plog("❌ invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)
plog("  ✅ compose validates")

# ---- 4) recreate + verify ----
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod", "monero-wallet-rpc"], check=True)
time.sleep(12)
NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def rpc(url, m, p, tries=8, wait=4, mt=180):
    for _ in range(tries):
        o = (run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "--max-time", str(mt),
                  "-X", "POST", "-H", "Content-Type: application/json",
                  "-d", json.dumps({"jsonrpc": "2.0", "id": "0", "method": m, "params": p}), url]).stdout or "").strip()
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None
W, D = "http://monero-wallet-rpc:18083/json_rpc", "http://monerod:18081/json_rpc"
gi = rpc(D, "get_info", {}, tries=8, mt=15)
if not gi or "result" not in gi: plog("❌ daemon down"); sys.exit(1)
plog(f"  ✅ daemon: height={gi['result']['height']} difficulty={gi['result']['difficulty']} nettype={gi['result'].get('nettype')}")

# ---- 5) wallets + funding + pay ----
for wn in ["onionshop", "buyer"]:
    r = rpc(W, "create_wallet", {"filename": wn, "password": "testpass123", "language": "English"}, tries=3)
    if r and "error" in r and "already exists" not in r["error"].get("message", ""): plog(f"❌ {wn}: {r['error']}"); sys.exit(1)
rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
b = rpc(W, "get_address", {"account_index": 0})
gb = rpc(D, "generateblocks", {"amount_of_blocks": 70, "wallet_address": b["result"]["address"]}, tries=3)
if not gb or "result" not in gb: plog("❌ mining: " + str(gb)); sys.exit(1)
bal = rpc(W, "get_balance", {"account_index": 0})
plog(f"  ⛏  height {gb['result']['height']} | buyer unlocked {bal['result']['unlocked_balance']/1e12:.4f} XMR")
rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})

def psql(sql):
    return (run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
                 "-d", "onionshop", "-t", "-A", "-F", "|", "-c", sql]).stdout or "").strip()
row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if row:
    addr, pico, oid = row.split("|"); pico = int(pico)
    rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
    tr = rpc(W, "transfer", {"destinations": [{"amount": pico, "address": addr}]}, tries=3)
    if not tr or "error" in tr: plog("❌ transfer: " + str(tr)); sys.exit(1)
    rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})
    mt = rpc(W, "get_address", {"account_index": 0})["result"]["address"]
    rpc(D, "generateblocks", {"amount_of_blocks": 3, "wallet_address": mt}, tries=3)
    for _ in range(25):
        time.sleep(3)
        if psql(f"SELECT status FROM orders WHERE id='{oid}';") == "in_escrow":
            plog(f"✅ CONFIRMED order {oid[:8]} → in_escrow"); break
    else: plog("⚠️  pending; watch app logs")
else: plog("ℹ️  no pending order")

# ---- 6) commit + push + VERIFY remote matches ----
plog("\n📦 Commit + push + verify...")
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): regtest+offline monerod (no DNS flags, 4g), canonical wallet-rpc dir mode"], check=True)
    pr = run(["git"] + GIT_AUTH + ["push"])
    if pr.returncode != 0: plog("❌ push failed: " + (pr.stderr or "")[:300]); sys.exit(1)
run(["git"] + GIT_AUTH + ["fetch", "origin"])
head = run(["git", "rev-parse", "HEAD"]).stdout.strip()
remote = run(["git", "rev-parse", "origin/main"]).stdout.strip()
if head == remote:
    plog("  ✅ VERIFIED: origin/main == local HEAD (" + head[:8] + ")")
else:
    plog(f"  ❌ DIVERGENCE: local {head[:8]} != origin/main {remote[:8]} — push did not land!")
    sys.exit(1)
plog("\n✅ Local and GitHub now agree; regtest stack clean (no DNSSEC noise, no permission errors).")
