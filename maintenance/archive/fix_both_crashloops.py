#!/usr/bin/env python3
import subprocess, sys, os, json, time, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
def read(): return open(P).read()
def write(s): open(P, "w").write(s)
def valid():
    v = run(["docker", "compose", "config", "--quiet"])
    if v.returncode != 0:
        plog("❌ compose invalid"); plog((v.stdout or "")+(v.stderr or "")); sys.exit(1)

# ---------- 1) monerod: keep stdin open ----------
plog("🔧 monerod: adding stdin_open: true (prevents 'EOF on stdin' exit)...")
s = read()
anchor = "      - /mnt/secure_monero/daemon:/home/monero/.bitmonero\n"
if "stdin_open: true" not in s:
    if anchor not in s: plog("❌ monerod volume anchor not found"); sys.exit(1)
    s = s.replace(anchor, anchor + "    stdin_open: true\n", 1)
    write(s); plog("  ✅ added")
valid()

# ---------- 2) wallet-rpc: wallet-dir ONLY (drop wallet-file/password) ----------
plog("🔧 wallet-rpc: removing --wallet-file/--password (incompatible with --wallet-dir)...")
s = read()
s = s.replace("      - --wallet-file=/home/monero/wallet_data/onionshop\n", "")
s = s.replace("      - --password=testpass123\n", "")
write(s); valid(); plog("  ✅ wallet-dir mode only")

# ---------- 3) recreate monerod, verify no EOF exit ----------
plog("\n🔄 Recreating monerod...")
run(["docker", "compose", "stop", "monerod"]); run(["docker", "compose", "rm", "-f", "monerod"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monerod"], check=True)
time.sleep(20)
m = run(["docker", "compose", "logs", "--tail", "15", "monerod"]).stdout
if "EOF on stdin" in m:
    plog("⚠️  still EOF-exiting; adding --non-interactive fallback...")
    s = read()
    s = s.replace("      - --rpc-bind-port 18081\n", "      - --rpc-bind-port 18081\n      - --non-interactive\n", 1)
    write(s); valid()
    run(["docker", "compose", "up", "-d", "--force-recreate", "monerod"]); time.sleep(15)
    m = run(["docker", "compose", "logs", "--tail", "15", "monerod"]).stdout
if "core RPC server started ok" in m and "EOF on stdin" not in m:
    plog("  ✅ monerod RPC up on 18081, staying alive")
else:
    plog("❌ monerod still unhealthy:\n" + m); sys.exit(1)

# ---------- 4) recreate wallet-rpc in wallet-dir mode ----------
plog("\n🔄 Recreating wallet-rpc (wallet-dir mode)...")
run(["docker", "compose", "stop", "monero-wallet-rpc"]); run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
time.sleep(10)
w = run(["docker", "compose", "logs", "--tail", "10", "monero-wallet-rpc"]).stdout
if "incompatible" in w or "Failed to initialize" in w:
    plog("❌ wallet-rpc still failing:\n" + w); sys.exit(1)
plog("  ✅ wallet-rpc serving (no wallet open yet)")

NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def rpc(method, params):
    payload = json.dumps({"jsonrpc": "2.0", "id": "0", "method": method, "params": params})
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl",
                "-s", "-X", "POST", "-H", "Content-Type: application/json",
                "-d", payload, "http://monero-wallet-rpc:18083/json_rpc"]).stdout

# ---------- 5) create + open wallet via RPC ----------
plog("\n🔑 create_wallet...")
r = rpc("create_wallet", {"filename": "onionshop", "password": "testpass123", "language": "English"})
plog("  " + r[:200])
if "error" in r and "already exists" not in r: sys.exit(1)
plog("🔑 open_wallet...")
r = rpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})
plog("  " + r[:200])
if "error" in r: sys.exit(1)
r = rpc("get_address", {"account_index": 0})
addr = json.loads(r).get("result", {}).get("address", "")
if not addr: plog("❌ no address: " + r); sys.exit(1)
plog("\n📬 DEPOSIT ADDRESS:\n   " + addr)
with open("/mnt/secure_monero/wallet/onionshop.address.txt", "w") as f: f.write(addr + "\n")

# ---------- 6) switch to wallet-file for auto-open on reboot ----------
plog("\n🔧 Switching wallet-rpc to --wallet-file (auto-open on reboot)...")
s = read()
s = s.replace("      - --wallet-dir=/home/monero/wallet_data\n",
              "      - --wallet-file=/home/monero/wallet_data/onionshop\n      - --password=testpass123\n", 1)
write(s); valid()
run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"]); time.sleep(10)
w = run(["docker", "compose", "logs", "--tail", "8", "monero-wallet-rpc"]).stdout
plog("  wallet-rpc now: " + ("✅ opened wallet" if ("Opened wallet" in w or "Run server thread" in w) else "⚠️ check logs:\n" + w))

# ---------- 7) commit ----------
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): monerod stdin_open; wallet-rpc dir-then-file bootstrap"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("✅ committed + pushed")

plog("\n" + "="*70)
plog("🎉 TESTNET STACK LIVE")
plog(f"📬 Fund this address with testnet XMR:\n   {addr}")
plog("🚀 Then: docker compose restart app && docker compose logs -f app | grep xmr:")
plog("="*70)
