package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixme2N06N07N08N09Pins(t *testing.T) {
	cs, err := os.ReadFile("catalog_store.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(cs)
	if !strings.Contains(s, "var _ DisputeStore = (*PGCatalogStore)(nil)") {
		t.Fatalf("N-09: compile-time DisputeStore assertion missing")
	}
	if !strings.Contains(s, "not a party to this dispute") || !strings.Contains(s, "dispute already resolved") {
		t.Fatalf("N-09/N-18: party guard and execrows semantics missing")
	}
	ah, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ah), "backupOK := false") || !strings.Contains(string(ah), "consumeBackupCode(ctx, a.auth, user, bc)") {
		t.Fatalf("N-06: backup codes must be redeemable at /login/2fa")
	}
	g, err := os.ReadFile("gate.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(g), "template.HTMLEscapeString(notice)") || !strings.Contains(string(g), "gateDevKeyWarn") {
		t.Fatalf("N-07: notice escaping / loud dev-key warning missing")
	}
	pw, err := os.ReadFile("password.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pw), "m > 1<<20") {
		t.Fatalf("N-08: argon2 params must be capped")
	}
}
