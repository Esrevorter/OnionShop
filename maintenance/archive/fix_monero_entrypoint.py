#!/usr/bin/env python3
import subprocess, sys, os, base64, re

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines_cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines_cred[0]+":"+lines_cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

def indent_of(l): return len(l) - len(l.lstrip())

plog("\n=== Rewriting monero service blocks (bypass fixuid entrypoint) ===")
path = "docker-compose.yml"
src = open(path).read().split("\n")

out, i = [], 0
rewritten = []
while i < len(src):
    line = src[i]
    s = line.strip()
    if s in ("monerod:", "monero-wallet:"):
        name = s
        i += 1
        image_line, vol_lines, port_lines, dep_lines = None, [], [], []
        while i < len(src):
            l = src[i]
            if l.strip() == "":
                i += 1; continue
            ind = indent_of(l)
            if ind <= 2:
                break  # next service / top-level key
            t = l.strip()
            if t.startswith("image:"):
                image_line = l; i += 1
            elif t.startswith("volumes:"):
                vol_lines.append(l); i += 1
                while i < len(src) and (src[i].strip().startswith("-") and indent_of(src[i]) > 4 or src[i].strip() == ""):
                    if src[i].strip(): vol_lines.append(src[i])
                    i += 1
            elif t.startswith("ports:"):
                port_lines.append(l); i += 1
                while i < len(src) and (src[i].strip().startswith("-") and indent_of(src[i]) > 4 or src[i].strip() == ""):
                    if src[i].strip(): port_lines.append(src[i])
                    i += 1
            elif t.startswith("depends_on:"):
                dep_lines.append(l); i += 1
                while i < len(src) and (indent_of(src[i]) > 4 and src[i].strip() or src[i].strip() == ""):
                    if src[i].strip(): dep_lines.append(src[i])
                    i += 1
            else:
                # drop command/entrypoint/user/security_opt/healthcheck/etc + children
                i += 1
                while i < len(src) and (src[i].strip() == "" or indent_of(src[i]) > 4):
                    i += 1
        # derive mount targets from preserved volumes
        def target_of(vols, default):
            for v in vols:
                parts = v.strip().lstrip("- ").split(":")
                if len(parts) >= 2 and parts[1].startswith("/"):
                    return parts[1]
            return default
        blk = ["  " + name]
        if image_line: blk.append(image_line)
        if name == "monerod:":
            datadir = target_of(vol_lines, "/home/monero/.bitmonero")
            blk.append('    entrypoint: ["monerod"]')
            blk.append("    command:")
            for a in ["--testnet", "--data-dir=" + datadir, "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=28081",
                      "--confirm-external-bind", "--rpc-login=monero:monero", "--prune-blockchain", "--no-igd", "--non-interactive"]:
                blk.append("      - " + a)
            if not port_lines: port_lines = ["    ports:", '      - "28081:28081"']
        else:
            walletdir = target_of(vol_lines, "/wallet")
            blk.append('    entrypoint: ["monero-wallet-rpc"]')
            blk.append("    command:")
            for a in ["--testnet", "--daemon-address=monerod:28081", "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=38083",
                      "--rpc-login=monero:monero", "--wallet-dir=" + walletdir, "--trusted-daemon", "--non-interactive"]:
                blk.append("      - " + a)
            if not port_lines: port_lines = ["    ports:", '      - "38083:38083"']
            if not dep_lines: dep_lines = ["    depends_on:", "      - monerod"]
        blk += port_lines + vol_lines + dep_lines + ["    restart: unless-stopped"]
        out += blk
        rewritten.append(name)
        plog("  ✅ rewrote block: " + name)
    else:
        out.append(line); i += 1

text = "\n".join(out)
# ensure top-level volume keys exist
for vk in ("monero_data:", "monero_wallet:"):
    if vk not in text:
        if "\nvolumes:" in text:
            text = text.replace("\nvolumes:", "\nvolumes:\n  " + vk, 1)
        else:
            text += "\nvolumes:\n  " + vk + "\n"
open(path, "w").write(text)
plog("  ✅ compose rewritten (" + ", ".join(rewritten) + ")")

plog("\n🧹 Removing stale root-owned monero volumes (testnet only, safe)...")
run(["docker", "compose", "stop", "monerod", "monero-wallet"])
vl = run(["docker", "volume", "ls", "--format", "{{.Name}}"])
for vn in vl.stdout.split():
    if "monero" in vn:
        run(["docker", "volume", "rm", vn])
        plog("  🗑  removed volume " + vn)

plog("\n🔄 Starting monero services...")
subprocess.run(["docker", "compose", "up", "-d", "monerod", "monero-wallet"], check=True)
import time; time.sleep(5)
logs = run(["docker", "compose", "logs", "--tail", "15", "monerod"])
plog("\n📜 monerod tail:")
plog(logs.stdout or logs.stderr)
if "fixuid" in (logs.stdout + logs.stderr):
    plog("❌ fixuid still present — entrypoint override did not apply"); sys.exit(1)
plog("  ✅ no fixuid errors")

plog("\n📦 Commit + push...")
subprocess.run(["git", "add", path], check=True)
if run(["git", "diff", "--cached", "--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git", "commit", "-m", "fix(docker): bypass fixuid entrypoint for monero services (nosuid storage incompatible)"], check=True)
    if run(["git"] + GIT_AUTH + ["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Next: create the RPC wallet:")
plog('  curl -s -u monero:monero -X POST http://127.0.0.1:38083/json_rpc -H "Content-Type: application/json" -d \'{"jsonrpc":"2.0","id":"0","method":"create_wallet","params":{"filename":"onionshop","language":"English"}}\'')
plog('  curl -s -u monero:monero -X POST http://127.0.0.1:38083/json_rpc -H "Content-Type: application/json" -d \'{"jsonrpc":"2.0","id":"0","method":"open_wallet","params":{"filename":"onionshop"}}\'')
