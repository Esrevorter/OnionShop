package server

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The site authenticates with a PGP second factor. A test that only checks
// "login returned true" would still pass if 2FA were bypassed or removed, so this
// asserts both directions through the real harness: a full login MUST report that it
// solved a PGP challenge, and a password-only attempt MUST NOT authenticate.
func TestPGPSecondFactorEnforced(t *testing.T) {
	recordLiveGate(t)
	if _, err := os.Stat("../../vet/roles.json"); err != nil {
		if os.Getenv("ONIONSHOP_REQUIRE_LIVE_VET") == "1" {
			t.Fatalf("%s: live vet fixture vet/roles.json is required but missing: %v", t.Name(), err)
		}
		t.Skip("LIVE-STACK ONLY: vet/roles.json absent — this run does NOT check it (dev gate sets ONIONSHOP_REQUIRE_LIVE_VET=1 to enforce)")
	}
	// U-234: vetlib solves the CAPTCHA from the sr-only TEXT affordance, which
	// CAPTCHA_TEXT_ALT=0 deliberately removes (production, and CI). Without this
	// probe the test fails for a posture reason, not a 2FA regression. The skip
	// states plainly that the live check did NOT run — it is not a pass.
	probe, perr := exec.Command("bash", "-c",
		`cd "$(git rev-parse --show-toplevel)" && python3 - <<'PY'
import sys
sys.path.insert(0, "vet")
from vetlib import Client, load_creds, solve_captcha
BASE, ROLES = load_creds("vet/roles.json")
c = Client(BASE)
r = c.get("/login")
if r is None or r.status != 200:
    print("PROBE_ERROR"); sys.exit(0)
ans, _ = solve_captcha(r.body)
print("TEXT_CAPTCHA_OK" if ans else "NO_TEXT_CAPTCHA")
PY`).CombinedOutput()
	ps := strings.TrimSpace(string(probe))
	if perr != nil || strings.Contains(ps, "PROBE_ERROR") {
		t.Fatalf("%s: could not probe the live login page: %v\n%s", t.Name(), perr, probe)
	}
	if strings.Contains(ps, "NO_TEXT_CAPTCHA") {
		t.Skip("LIVE CHECK NOT RUN: the stack renders no text CAPTCHA affordance (CAPTCHA_TEXT_ALT=0, production posture). " +
			"vetlib cannot solve an image-only challenge, so PGP-2FA enforcement is UNVERIFIED by this run.")
	}
	out, err := exec.Command("bash", "-c",
		`cd "$(git rev-parse --show-toplevel)" && python3 - <<'PY'
import sys
sys.path.insert(0, "vet")
from vetlib import Client, load_creds, login_password_only
BASE, ROLES = load_creds("vet/roles.json")
fail = []

# 1. full login must traverse and solve the PGP challenge
c = Client(BASE)
ok, note = c.login(ROLES["vendor"]["user"], ROLES["vendor"]["pass"])
if not ok:
    fail.append("full login failed: " + str(note))
elif not getattr(c, "pgp_2fa_used", False):
    fail.append("login succeeded WITHOUT solving a PGP challenge (2FA not enforced?)")
else:
    acct = c.get("/account")
    if acct.status != 200 or "Log out" not in acct.body:
        fail.append("pgp-solved login did not establish a session")
    c.logout()

# 2. password-only must NOT authenticate
c2, r = login_password_only(BASE, ROLES["vendor"]["user"], ROLES["vendor"]["pass"])
if r is None:
    fail.append("password-only POST produced no response")
else:
    if "BEGIN PGP MESSAGE" not in r.body:
        fail.append("password-only login did not present a PGP challenge")
    acct = c2.get("/account")
    if acct.status == 200 and "Log out" in acct.body:
        fail.append("PASSWORD-ONLY LOGIN ESTABLISHED A SESSION (2FA bypassed)")

if fail:
    print("FAIL: " + "; ".join(fail)); sys.exit(1)
print("OK: PGP 2FA enforced and solved")
PY`).CombinedOutput()
	if err != nil {
		t.Fatalf("pgp 2fa check failed: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "FAIL:") {
		t.Fatalf("%s", out)
	}
	t.Log(strings.TrimSpace(string(out)))
}
