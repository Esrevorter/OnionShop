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
		p := filepath.Join(up, "internal", "server", "withdrawal_handlers.go")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Skip("withdrawal_handlers.go not locatable")
	}
	m := regexp.MustCompile(`(?s)if status == "paid" \{.*?\n\t\}`).FindString(src)
	if m == "" {
		t.Fatal("payout branch not found")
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
