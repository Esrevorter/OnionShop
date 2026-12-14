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
