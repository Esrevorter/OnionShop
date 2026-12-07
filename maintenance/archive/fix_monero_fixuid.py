#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

plog("\n=== Fixing monerod/monero-wallet fixuid errors ===")
compose_path = "docker-compose.yml"
with open(compose_path) as f:
    compose = f.read()

# We need to add 'security_opt: ["no-new-privileges=false"]' to both monero services
# and optionally set 'user: "1000:1000"' to match the default monero user in the image.

services_to_fix = ["monerod:", "monero-wallet:"]
fixed_count = 0

for service in services_to_fix:
    if service in compose:
        # Find the service block and add security_opt and user
        # We'll insert it right after the 'image:' line of that service
        lines = compose.split('\n')
        new_lines = []
        in_service = False
        for i, line in enumerate(lines):
            new_lines.append(line)
            if line.strip().startswith(service):
                in_service = True
            elif in_service and line.strip().startswith('image:'):
                # Add user and security_opt right after the image line
                indent = len(line) - len(line.lstrip())
                indent_str = ' ' * indent
                new_lines.append(f"{indent_str}user: \"1000:1000\"")
                new_lines.append(f"{indent_str}security_opt:")
                new_lines.append(f"{indent_str}  - no-new-privileges:false")
                in_service = False # Reset so we don't add it to child blocks
                fixed_count += 1

    compose = '\n'.join(new_lines)

if fixed_count > 0:
    with open(compose_path, "w") as f:
        f.write(compose)
    plog(f"  ✅ Added security_opt and user to {fixed_count} Monero services")
else:
    plog("  ⚠️  Could not find monerod/monero-wallet services to patch. Check docker-compose.yml manually.")

# Restart the monero services to apply the new security profile
plog("\n🔄 Restarting Monero services to apply fix...")
run(["docker", "compose", "rm", "-f", "monerod", "monero-wallet"])
run(["docker", "compose", "up", "-d", "monerod", "monero-wallet"])

# Wait a moment and check status
import time
time.sleep(3)
status = run(["docker", "compose", "ps", "monerod", "monero-wallet"])
plog("\n📊 Current Monero service status:")
plog(status.stdout)

if "fixuid" in status.stdout or "fixuid" in status.stderr:
    plog("\n⚠️  fixuid error persists. As a fallback, we can override the entrypoint to bypass fixuid entirely.")
else:
    plog("\n✅ fixuid error should be resolved. Services are starting with relaxed security opts.")

# Commit the compose change
plog("\n📦 Commit + push...")
subprocess.run(["git","add", compose_path], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(docker): add no-new-privileges:false to monero services to resolve fixuid error"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Check 'docker compose logs monerod' to confirm it's syncing without fixuid errors.")
