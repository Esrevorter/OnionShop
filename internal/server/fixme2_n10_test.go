package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixme2N10N11N12N13O02O04Pins(t *testing.T) {
	au, err := os.ReadFile("admin_user_admin.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(au)
	if !strings.Contains(s, "ValidatePasswordStrength(password)") || !strings.Contains(s, "RETURNING id`, username, hash, role).Scan(&newUID)") {
		t.Fatalf("N-10: admin create must reuse policy and bind vendor row to RETURNING id")
	}
	ah, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ah), "func sanitizeHostHeader") || !strings.Contains(string(ah), "production requires a SessionInvalidator") {
		t.Fatalf("N-11/N-12: host sanitisation / mandatory invalidator missing")
	}
	asx, err := os.ReadFile("account_security.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(asx), "_ = a.InvalidateUserSessions") {
		t.Fatalf("N-12: invalidation errors must propagate")
	}
	k, err := os.ReadFile("checkout_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(k), "could not verify that refund address") {
		t.Fatalf("N-13: checkout refund address must be daemon-validated")
	}
	o, err := os.ReadFile("overpay_store.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(o), "broadcast failed for %s: %v\", g.addr") {
		t.Fatalf("O-02: full address must not be logged")
	}
	m, err := os.ReadFile("maintenance.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(m), "maintenanceAdminVerified") {
		t.Fatalf("O-04: maintenance exemption must verify role live")
	}
	if got := sanitizeHostHeader("Evil.Example.COM:443/<script>"); got != "evil.example.com:443script" {
		t.Fatalf("N-11: sanitizeHostHeader = %q", got)
	}
}
