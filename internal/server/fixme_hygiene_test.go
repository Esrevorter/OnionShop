package server

import (
	"os"
	"strings"
	"testing"
)

func hsrc(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFixmeHygienePins(t *testing.T) {
	if strings.Count(hsrc(t, "router.go"), "r.NotFound(") != 1 {
		t.Fatalf("F-22: exactly one r.NotFound registration")
	}
	for _, f := range []string{"wallet_ledger.go", "messaging_store.go", "tiers.go", "catalog_handlers.go", "ships_from.go", "user_hides.go", "messaging_handlers.go"} {
		s := hsrc(t, f)
		if strings.Contains(s, "_ = pool.QueryRow") || strings.Contains(s, "_, _ = pool.Exec") {
			t.Fatalf("F-21: %s still ignores a cosmetic scan/write", f)
		}
	}
}
