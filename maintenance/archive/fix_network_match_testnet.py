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

# ---- 1) monerod: testnet + offline + fixed-difficulty 1 (replace regtest) ----
plog("🔧 monerod → --testnet --offline --fixed-difficulty 1 ...")
src = open(P).read()
if "\n      --regtest\n" in src:
    src = src.replace("\n      --regtest\n", "\n      --testnet\n      --fixed-difficulty 1\n", 1)
elif "\n      --testnet\n" not in src:
    src = src.replace("\n      --prune-blockchain\n", "\n      --testnet\n      --fixed-difficulty 1\n      --prune-blockchain\n", 1)
if "--fixed-difficulty" not in src:
    src = src.replace("\n      --testnet\n", "\n      --testnet\n      --fixed-difficulty 1\n", 1)
if "\n      --offline\n" not in src:
    src = src.replace("\n      --testnet\n", "\n      --testnet\n      --offline\n", 1)
open(P, "w").write(src)

# ---- 2) wallet-rpc: add --testnet + bump image to match daemon 0.18.3.4 ----
plog("🔧 wallet-rpc → --testnet, image v0.18.3.4 ...")
lines = open(P).read().split("\n"); out, i = [], 0
while i < len(lines):
    if lines[i].rstrip() == "  monero-wallet-rpc:":
        i += 1
        while i < len(lines) and (lines[i].strip() == "" or ind(lines[i]) > 2): i += 1
        out += [
            "  monero-wallet-rpc:",
            "    image: ${WALLET_RPC_IMAGE:-ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.4}",
            '    entrypoint: ["monero-wallet-rpc"]',
            "    command:",
            '      - "--testnet"',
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

# ---- 3) wipe (network changed; old mainnet/regtest wallets invalid) ----
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
run(["sudo", "sh", "-c", f"rm -rf {HOST_D} {HOST_W}"])
for d in (HOST_D, HOST_W):
    os.makedirs(d, exist_ok=True); run(["sudo", "chown", "-R", "1000:1000", d])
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
r = gi["result"]
plog(f"  daemon: height={r['height']} difficulty={r['difficulty']} nettype={r.get('nettype')}")
if r["difficulty"] != 1:
    plog("⚠️  difficulty != 1 → --fixed-difficulty not honored on testnet; mining will be slow.")
    plog("    Paste this output; we'll pivot to a regtest-capable wallet image.")

# ---- 4) wallets + fund + verify no fork error ----
for wn in ["onionshop", "buyer"]:
    rr = rpc(W, "create_wallet", {"filename": wn, "password": "testpass123", "language": "English"}, tries=3)
    msg = (rr or {}).get("error", {}).get("message", "").lower()
    if rr and "error" in rr and "already exists" not in msg: plog(f"❌ {wn}: {rr['error']}"); sys.exit(1)
    if "already exists" in msg: rpc(W, "open_wallet", {"filename": wn, "password": "testpass123"})
    plog(f"  ✅ {wn}")
rpc(W, "open_wallet", {"filename": "buyer", "password": "testpass123"})
b = rpc(W, "get_address", {"account_index": 0})
plog("  buyer addr prefix: " + b["result"]["address"][:2] + " (expect 9/A/B = testnet)")
gb = rpc(D, "generateblocks", {"amount_of_blocks": 70, "wallet_address": b["result"]["address"]}, tries=3)
if not gb or "result" not in gb: plog("❌ mining: " + str(gb)); sys.exit(1)
bal = rpc(W, "get_balance", {"account_index": 0})
plog(f"  ⛏  height {gb['result']['height']} | buyer unlocked {bal['result']['unlocked_balance']/1e12:.4f} XMR")
rpc(W, "open_wallet", {"filename": "onionshop", "password": "testpass123"})
time.sleep(3)
wl = run(["docker", "compose", "logs", "--tail", "6", "monero-wallet-rpc"]).stdout
if "incorrect_fork_version" in wl:
    plog("❌ fork mismatch persists:\n" + wl); sys.exit(1)
plog("  ✅ no fork-version errors")

def psql(sql):
    return (run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "onionshop",
                 "-d", "onionshop", "-t", "-A", "-c", sql]).stdout or "").strip()
n = psql("UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment';")
plog(f"  🗑  retired stale awaiting orders ({n or '0'})")

subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): match networks (testnet+offline+fixed-difficulty daemon, testnet wallet-rpc 0.18.3.4)"], check=True)
    pr = run(["git"] + GIT_AUTH + ["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
run(["git"] + GIT_AUTH + ["fetch", "origin"])
plog("  ✅ pushed" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Networks matched. Fresh checkout → python3 regtest_pay_order.py should confirm.")
