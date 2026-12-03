package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// A refund broadcast followed by a canceled ledger post would return funds with no
// books entry. refundOrder must run its money effects on a detached context, scoped
// to one order so a batch loop cannot exhaust the deadline mid-run.
func TestRefundMoneyEffectsUseDetachedContext(t *testing.T) {
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "internal", "server", "order_notifications.go")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Skip("order_notifications.go not locatable")
	}
	m := regexp.MustCompile(`(?s)func refundOrder\b.*?\n\}`).FindString(src)
	if m == "" {
		t.Fatal("refundOrder not found")
	}
	if !regexp.MustCompile(`context\.Background\(\)`).MatchString(m) {
		t.Fatal("refundOrder has no detached context")
	}
	for _, want := range []string{"PostEscrowRefund(moneyCtx,", "provider.SendTransaction(moneyCtx,"} {
		if !regexp.MustCompile(regexp.QuoteMeta(want)).MatchString(m) {
			t.Fatalf("refund money effect still on the caller context: %s", want)
		}
	}
}
