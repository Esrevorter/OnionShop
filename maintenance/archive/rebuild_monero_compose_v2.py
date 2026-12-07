#!/usr/bin/env python3
import subprocess, sys, os, base64, shutil, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
def ind(l): return len(l) - len(l.lstrip())

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

P = "docker-compose.yml"
BAK = P + ".bak_monero"
shutil.copy(P, BAK)
plog("🛟 backup saved to " + BAK)

src = open(P).read().split("\n")

# 1) Find and remove ALL monero-related service blocks, capturing config
captured = {}
out, i = [], 0
while i < len(src):
    l = src[i]
    t = l.strip()
    # Match any service key that contains monero or is monerod
    if t.endswith(":") and ("monero" in t.lower() or t == "monerod:"):
        name = t[:-1]
        base = ind(l)
        cap = {"image": None, "vols": []}
        in_volumes = False
        i += 1
        while i < len(src):
            c = src[i]
            if c.strip() == "": i += 1; continue
            if ind(c) <= base: break
            ct = c.strip()
            if ct.startswith("image:"):
                cap["image"] = ct.split(":", 1)[1].strip()
            elif ct == "volumes:":
                in_volumes = True
            elif in_volumes and ct.startswith("- "):
                cap["vols"].append(ct[2:].strip())
            elif in_volumes and not ct.startswith("- "):
                in_volumes = False
            i += 1
        captured[name] = cap
        plog(f"  🗑  removed block: {name} (image={cap['image']}, vols={cap['vols']})")
    else:
        out.append(l); i += 1

# 2) Reconstruct clean blocks
mon_img = None
wal_img = None
mon_vols = []
wal_vols = []

for name, cap in captured.items():
    if "wallet" in name:
        wal_img = wal_img or cap["image"]
        wal_vols = wal_vols or cap["vols"]
    else:
        mon_img = mon_img or cap["image"]
        mon_vols = mon_vols or cap["vols"]

# Fallbacks if not captured
mon_img = mon_img or "ghcr.io/sethforprivacy/simple-monerod:latest"
wal_img = wal_img or mon_img 
if not mon_vols: mon_vols = ["monero_data:/home/monero/.bitmonero"]
if not wal_vols: wal_vols = ["monero_wallet:/wallet"]

blk = []
blk.append("  monerod:")
blk.append(f"    image: {mon_img}")
blk.append('    entrypoint: ["monerod"]')
blk.append("    command:")
for a in ["--testnet", "--data-dir=/home/monero/.bitmonero", "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=28081",
          "--confirm-external-bind", "--rpc-login=monero:monero", "--prune-blockchain", "--no-igd", "--non-interactive"]:
    blk.append(f"      - {a}")
blk.append("    ports:")
blk.append('      - "28081:28081"')
blk.append("    volumes:")
for v in mon_vols: blk.append(f"      - {v}")
blk.append("    restart: unless-stopped")

blk.append("  monero-wallet-rpc:")
blk.append(f"    image: {wal_img}")
blk.append('    entrypoint: ["monero-wallet-rpc"]')
blk.append("    command:")
for a in ["--testnet", "--daemon-address=monerod:28081", "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=38083",
          "--rpc-login=monero:monero", "--wallet-dir=/wallet", "--trusted-daemon", "--non-interactive"]:
    blk.append(f"      - {a}")
blk.append("    depends_on:")
blk.append("      - monerod") # Valid YAML array format
blk.append("    ports:")
blk.append('      - "38083:38083"')
blk.append("    volumes:")
for v in wal_vols: blk.append(f"      - {v}")
blk.append("    restart: unless-stopped")

# 3) Insert at the end of the services section
si = next((k for k, l in enumerate(out) if l.strip() == "services:"), None)
if si is None:
    plog("❌ no services: key found"); sys.exit(1)

end = len(out)
for k in range(si + 1, len(out)):
    if out[k].strip() and ind(out[k]) == 0:
        end = k
        break
out[end:end] = blk
text = "\n".join(out)

# 4) Write and validate
open(P, "w").write(text)
plog("  ✅ inserted clean monerod + monero-wallet-rpc blocks")

v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose validation failed — restoring backup")
    plog((v.stdout or "") + (v.stderr or ""))
    shutil.copy(BAK, P)
    sys.exit(1)
plog("  ✅ docker compose config validates")

# 5) Clean and start
run(["docker", "compose", "stop", "monerod", "monero-wallet-rpc"])
subprocess.run(["docker", "compose", "up", "-d", "monerod", "monero-wallet-rpc"], check=True)
time.sleep(5)
logs = run(["docker", "compose", "logs", "--tail", "12", "monerod"])
plog("\n📜 monerod tail:\n" + (logs.stdout or logs.stderr))

# 6) Commit
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): robustly rebuild monero compose (preserve /mnt vols, fix depends_on)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

os.remove(BAK)
plog("\n✅ Compose rebuilt successfully.")
plog("\nNext steps to create the RPC wallet:")
plog('1. curl -s -u monero:monero -X POST http://127.0.0.1:38083/json_rpc -H "Content-Type: application/json" -d \'{"jsonrpc":"2.0","id":"0","method":"create_wallet","params":{"filename":"onionshop","language":"English"}}\'')
plog('2. curl -s -u monero:monero -X POST http://127.0.0.1:38083/json_rpc -H "Content-Type: application/json" -d \'{"jsonrpc":"2.0","id":"0","method":"open_wallet","params":{"filename":"onionshop"}}\'')
