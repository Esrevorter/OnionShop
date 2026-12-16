package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The claim revert ran on the request context and failed with "context canceled"
// when the client disconnected, stranding a withdrawal at 'paid' with no tx and no
// legs. Every money-side effect in the payout branch must use a detached context.
func TestPayoutMoneyEffectsUseDetachedContext(t *testing.T) {
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "internal", "server", "payout_execute.go")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Fatal("payout_execute.go not locatable — the pin must not silently disable")
	}
	m := regexp.MustCompile(`(?s)func executePayout\(.*?\n\}`).FindString(src)
	if m == "" {
		t.Fatal("executePayout not found")
	}
	for _, want := range []string{
		"pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved'",
		"pool.Exec(moneyCtx, `UPDATE withdrawals SET tx_hash",
		"RecordLedgerTx(moneyCtx,",
	} {
		if !regexp.MustCompile(regexp.QuoteMeta(want)).MatchString(m) {
			t.Fatalf("money effect not detached from the request context: %s", want)
		}
	}
	if !regexp.MustCompile(`context\.Background\(\)`).MatchString(m) {
		t.Fatal("payout branch has no detached context")
	}
}
