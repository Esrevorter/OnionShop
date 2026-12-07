#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

P = "docker-compose.yml"

# 1. Show exact current wallet-rpc block
plog("📋 Current wallet-rpc block in compose:")
plog(run(["sed", "-n", "/monero-wallet-rpc:/,/^  [a-z]/p", P]).stdout)

# 2. Inspect the actual command Docker is running
plog("\n🔍 Inspecting container's actual command:")
insp = run(["docker", "inspect", "onionshop-monero-wallet-rpc-1", 
            "--format={{.Config.Cmd}}"])
plog("  Cmd: " + insp.stdout.strip())
insp2 = run(["docker", "inspect", "onionshop-monero-wallet-rpc-1",
             "--format={{.Config.Entrypoint}}"])
plog("  Entrypoint: " + insp2.stdout.strip())

# 3. Get full logs to see the exact error
plog("\n📜 Full wallet-rpc logs:")
plog(run(["docker", "compose", "logs", "monero-wallet-rpc"]).stdout)

# 4. Test minimal command: just --regtest --wallet-dir
plog("\n🧪 Testing minimal wallet-rpc command...")
test = run(["docker", "run", "--rm", "--entrypoint", "monero-wallet-rpc",
            "-v", "/mnt/secure_monero/wallet:/home/monero/wallet_data",
            "ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3",
            "--regtest", "--wallet-dir=/home/monero/wallet_data",
            "--rpc-bind-ip=0.0.0.0", "--rpc-bind-port=18083",
            "--trusted-daemon", "--daemon-address=http://monerod:18081"])
plog("Exit code: " + str(test.returncode))
plog("Stdout: " + (test.stdout or "")[:500])
plog("Stderr: " + (test.stderr or "")[:500])

# 5. Try with space-separated args instead of =
plog("\n🧪 Testing with space-separated args:")
test2 = run(["docker", "run", "--rm", "--entrypoint", "monero-wallet-rpc",
             "-v", "/mnt/secure_monero/wallet:/home/monero/wallet_data",
             "ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3",
             "--regtest", "--wallet-dir", "/home/monero/wallet_data",
             "--rpc-bind-ip", "0.0.0.0", "--rpc-bind-port", "18083",
             "--trusted-daemon", "--daemon-address", "http://monerod:18081",
             "--disable-rpc-login"])
plog("Exit code: " + str(test2.returncode))
plog("Stderr: " + (test2.stderr or "")[:500])

if test2.returncode == 0 or "Binding on" in (test2.stderr or test2.stdout):
    plog("\n✅ Space-separated args work! Rewriting compose...")
    # Rewrite with space-separated args
    src = open(P).read()
    lines = src.split('\n')
    out, i = [], 0
    while i < len(lines):
        if lines[i].rstrip() == "  monero-wallet-rpc:":
            i += 1
            while i < len(lines) and (lines[i].strip() == "" or (len(lines[i]) - len(lines[i].lstrip())) > 2):
                i += 1
            out += [
                "  monero-wallet-rpc:",
                "    image: ${WALLET_RPC_IMAGE:-ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.3}",
                '    entrypoint: ["monero-wallet-rpc"]',
                "    command:",
                "      - --regtest",
                "      - --daemon-address",
                "      - http://monerod:18081",
                "      - --wallet-dir",
                "      - /home/monero/wallet_data",
                "      - --rpc-bind-ip",
                "      - 0.0.0.0",
                "      - --rpc-bind-port",
                "      - 18083",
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
                "      - /mnt/secure_monero/wallet:/home/monero/wallet_data",
                "    restart: unless-stopped",
            ]
        else:
            out.append(lines[i]); i += 1
    open(P, "w").write('\n'.join(out))
    plog("  ✅ Compose rewritten with space-separated args")
    
    v = run(["docker", "compose", "config", "--quiet"])
    if v.returncode != 0:
        plog("❌ compose invalid"); plog((v.stdout or "") + (v.stderr or "")); sys.exit(1)
    
    run(["docker", "compose", "stop", "monero-wallet-rpc"])
    run(["docker", "compose", "rm", "-f", "monero-wallet-rpc"])
    subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "monero-wallet-rpc"], check=True)
    time.sleep(10)
    
    logs = run(["docker", "compose", "logs", "--tail", "15", "monero-wallet-rpc"])
    plog("\n📜 New logs:")
    plog(logs.stdout or logs.stderr)
    
    if "Binding on" in (logs.stdout or "") or "Run server thread" in (logs.stdout or ""):
        plog("\n✅ wallet-rpc is now running!")
else:
    plog("\n⚠️  Both arg formats failed. Check logs above for the exact error.")
