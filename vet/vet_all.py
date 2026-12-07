#!/usr/bin/env python3
import subprocess, sys, os, time
here=os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, here)
from vetlib import preflight, load_creds
_base, _ = load_creds(os.path.join(here, "roles.json"))
_ok, _detail = preflight(_base)
print("preflight: "+_detail, flush=True)
if not _ok:
    print("\nStack unreachable — not running role scripts. Diagnose with:")
    print("  docker compose ps")
    print("  docker compose logs --tail=60 nginx app")
    print("  python3 vet_fix_connectivity.py")
    sys.exit(2)

roles=["buyer","vendor","operator","admin"]
extra=sys.argv[1:]
results={}
for r in roles:
    print("\n=== "+r+" ===", flush=True)
    p=subprocess.run([sys.executable, os.path.join(here,"vet_"+r+".py")]+extra)
    results[r]=p.returncode
L=["# Combined vet report — "+time.strftime("%Y-%m-%d %H:%M:%S"),"","| Role | Exit | Report |","|---|---|---|"]
for r in roles:
    L.append("| "+r+" | "+str(results[r])+" | vet/vet_"+r+".md |")
L+=["","## Known tradeoff surfaced by automation","",
    "The friction partial renders the CAPTCHA arithmetic prompt as HTML text next to the image.",
    "That is the screen-reader affordance, and it is also why these scripts can solve it. The",
    "CAPTCHA therefore provides friction, not bot resistance. The durable anti-abuse controls are",
    "per-identity rate limiting and the honeypot field. Decide explicitly whether to keep the text",
    "alternative (accessibility) and compensate with rate limits, rather than treating CAPTCHA as a",
    "security boundary.","",
    "## Recommended companion","",
    "Add the CI smoke job from TASKS.md 9.0: real compose boot, /health, captcha_token on GET /login,",
    "static asset 200, 8080 to HTTPS redirect, X-Frame-Options count == 1, TLS 1.2 refused, and a",
    "postgres-down regression that must render the container unhealthy. These scripts are the",
    "human-driven vet round; that job is the regression net.",""]
open(os.path.join(here,"VET_REPORT.md"),"w").write("\n".join(L))
subprocess.run([sys.executable, os.path.join(here,"consolidate.py")])
print("\nCombined: vet/VET_REPORT.md")
sys.exit(1 if any(v for v in results.values()) else 0)
