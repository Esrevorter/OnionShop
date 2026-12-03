package server

import "testing"

// The gate must never block the page that resolves it, or a privileged account
// would be permanently stranded.
func TestPGP2FAGateExemptions(t *testing.T) {
	for _, p := range []string{"/account/2fa/pgp", "/account/pgp", "/logout", "/static/shop.css", "/pgp", "/help"} {
		if !pgp2faPathExempt(p) {
			t.Fatalf("exempt path blocked: %s", p)
		}
	}
	for _, p := range []string{"/admin", "/admin/settings", "/wallet", "/orders", "/checkout", "/account/2fa/disable"} {
		if pgp2faPathExempt(p) {
			t.Fatalf("protected path exempt: %s", p)
		}
	}
	for _, role := range []string{"admin", "mod", "vendor"} {
		if !pgp2faRequiredRoles[role] {
			t.Fatalf("%s must require a second factor", role)
		}
	}
	if pgp2faRequiredRoles["customer"] {
		t.Fatal("customer must remain optional")
	}
}
