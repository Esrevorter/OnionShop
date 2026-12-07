#!/usr/bin/env python3
import subprocess, sys, os, base64, shutil, time

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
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

# ---- 1) delete ALL monerod/monero-wallet blocks, capture image+volumes ----
captured = {}
out, i = [], 0
while i < len(src):
    l = src[i]
    t = l.strip()
    if t in ("monerod:", "monero-wallet:"):
        name = t[:-1]
        base = ind(l)
        cap = {"image": None, "vols": []}
        i += 1
        while i < len(src):
            c = src[i]
            if c.strip() == "":
                i += 1; continue
            if ind(c) <= base:
                break
            ct = c.strip()
            if ct.startswith("image:") and cap["image"] is None:
                cap["image"] = ct.split(":", 1)[1].strip()
            if ct.startswith("- ") and ":" in ct[2:] and cap["vols"] is not None and any(ct[2:].split(":")[0].endswith(v) for v in ("monero_data", "monero_wallet")):
                cap["vols"].append(ct[2:])
            i += 1
        captured[name] = cap
        plog("  🗑  removed block: " + name + " (image=" + str(cap["image"]) + ")")
    else:
        out.append(l); i += 1

# ---- 2) strip duplicate top-level volume keys ----
out = [l for l in out if l.strip() not in ("monero_data:", "monero_wallet:")]

# ---- 3) build clean blocks ----
def vol_target(vols, default, key):
    for v in vols:
        parts = v.split(":")
        if len(parts) >= 2 and parts[0].strip() == key and parts[1].startswith("/"):
            return parts[1]
    return default

mon_img = (captured.get("monerod") or {}).get("image") or "ghcr.io/sethforprivacy/simple-monero:latest"
wal_img = (captured.get("monero-wallet") or {}).get("image") or mon_img
mon_vols = (captured.get("monerod") or {}).get("vols") or ["monero_data:/home/monero/.bitmonero"]
wal_vols = (captured.get("monero-wallet") or {}).get("vols") or ["monero_wallet:/wallet"]
datadir = vol_target(mon_vols, "/home/monero/.bitmonero", "monero_data")
walletdir = vol_target(wal_vols, "/wallet", "monero_wallet")

blk = []
blk.append("  monerod:")
blk.append("    image: " + mon_img)
blk.append('    entrypoint: ["monerod"]')
blk.append("    command:")
for a in ["--testnet", "--data-dir=" + datadir, "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=28081",
          "--confirm-external-bind", "--rpc-login=monero:monero", "--prune-blockchain", "--no-igd", "--non-interactive"]:
    blk.append("      - " + a)
blk.append("    ports:")
blk.append('      - "28081:28081"')
blk.append("    volumes:")
blk += ["      - " + v for v in mon_vols]
blk.append("    restart: unless-stopped")
blk.append("  monero-wallet:")
blk.append("    image: " + wal_img)
blk.append('    entrypoint: ["monero-wallet-rpc"]')
blk.append("    command:")
for a in ["--testnet", "--daemon-address=monerod:28081", "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=38083",
          "--rpc-login=monero:monero", "--wallet-dir=" + walletdir, "--trusted-daemon", "--non-interactive"]:
    blk.append("      - " + a)
blk.append("    depends_on:")
blk.append("      - monerod")
blk.append("    ports:")
blk.append('      - "38083:38083"')
blk.append("    volumes:")
blk += ["      - " + v for v in wal_vols]
blk.append("    restart: unless-stopped")

# ---- 4) insert at end of services section ----
si = next((k for k, l in enumerate(out) if l.strip() == "services:"), None)
if si is None:
    plog("❌ no services: key found"); sys.exit(1)
end = len(out)
for k in range(si + 1, len(out)):
    if out[k].strip() and ind(out[k]) == 0:
        end = k; break
out[end:end] = blk
text = "\n".join(out)

# ---- 5) ensure single top-level volumes keys ----
if "\nvolumes:" not in text:
    text += "\nvolumes:\n  monero_data:\n  monero_wallet:\n"
else:
    text = text.replace("\nvolumes:", "\nvolumes:\n  monero_data:\n  monero_wallet:", 1)
open(P, "w").write(text)
plog("  ✅ inserted single clean monerod + monero-wallet blocks")

# ---- 6) VALIDATE before doing anything destructive ----
v = run(["docker", "compose", "config", "--quiet"])
if v.returncode != 0:
    plog("❌ compose validation failed — restoring backup")
    plog((v.stdout or "") + (v.stderr or ""))
    shutil.copy(BAK, P)
    sys.exit(1)
plog("  ✅ docker compose config validates")

# ---- 7) clean stale volumes + start ----
run(["docker", "compose", "stop", "monerod", "monero-wallet"])
vl = run(["docker", "volume", "ls", "--format", "{{.Name}}"])
for vn in vl.stdout.split():
    if "monero" in vn:
        run(["docker", "volume", "rm", vn]); plog("  🗑  removed volume " + vn)
subprocess.run(["docker", "compose", "up", "-d", "monerod", "monero-wallet"], check=True)
time.sleep(5)
logs = run(["docker", "compose", "logs", "--tail", "12", "monerod"])
plog("\n📜 monerod tail:\n" + (logs.stdout or logs.stderr))
if "fixuid" in (logs.stdout + logs.stderr):
    plog("❌ fixuid still present"); sys.exit(1)

# ---- 8) commit ----
subprocess.run(["git", "add", P], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    subprocess.run(["git", "commit", "-m", "fix(docker): rebuild monero compose blocks (dedupe keys, bypass fixuid entrypoint)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")
os.remove(BAK)
plog("\n✅ Compose rebuilt and validated. Create the wallet:")
plog('  curl -s -u monero:monero -X POST http://127.0.0.1:38083/json_rpc -H "Content-Type: application/json" -d \'{"jsonrpc":"2.0","id":"0","method":"create_wallet","params":{"filename":"onionshop","language":"English"}}\'')
plog('  curl -s -u monero:monero -X POST http://127.0.0.1:38083/json_rpc -H "Content-Type: application/json" -d \'{"jsonrpc":"2.0","id":"0","method":"open_wallet","params":{"filename":"onionshop"}}\'')
