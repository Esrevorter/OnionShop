package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// A client disconnect must never abort a money effect. The withdrawal claim revert
// failed with "context canceled" and stranded a payout; releases share the hazard.
func TestReleaseMoneyEffectsUseDetachedContext(t *testing.T) {
	wd, _ := os.Getwd()
	root := ""
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		if _, err := os.Stat(filepath.Join(up, "internal", "server")); err == nil {
			root = up
			break
		}
	}
	if root == "" {
		t.Skip("repo root not locatable")
	}
	b, err := os.ReadFile(filepath.Join(root, "internal", "server", "order_actions.go"))
	if err != nil {
		t.Skip("order_actions.go unreadable")
	}
	m := regexp.MustCompile(`(?s)func \(a \*App\) handleOrderRelease\b.*?\n\}`).FindString(string(b))
	if m == "" {
		t.Fatal("handleOrderRelease not found")
	}
	if !regexp.MustCompile(`context\.Background\(\)`).MatchString(m) {
		t.Fatal("release has no detached context for money effects")
	}
	for _, want := range []string{"PostEscrowRelease(moneyCtx", "pool.Exec(moneyCtx, `UPDATE orders SET status='released'"} {
		if !regexp.MustCompile(regexp.QuoteMeta(want)).MatchString(m) {
			t.Fatalf("release money effect still on the request context: %s", want)
		}
	}
}
