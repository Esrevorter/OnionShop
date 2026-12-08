package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func f2src(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFixme2N01N04N05Pins(t *testing.T) {
	ck := f2src(t, "checkout_handlers.go")
	for _, msg := range []string{"Failed to finalize order totals.", "Failed to generate payment address.", "Failed to save payment details."} {
		if !regexp.MustCompile(`rollbackCheckout\(ctx, pool, checkoutRef, decremented\)\n\t*fail\("` + regexp.QuoteMeta(msg) + `"\)`).MatchString(ck) {
			t.Fatalf("N-01: %s must roll back decremented stock", msg)
		}
	}
	wd := f2src(t, "withdrawal_handlers.go")
	if !strings.Contains(wd, "N-04: re-check availability") || !strings.Contains(wd, "payout refused for %s, amount %d exceeds available %d") {
		t.Fatalf("N-04: payout must re-check availability under the claim")
	}
	pp := f2src(t, "payment_poller.go")
	if strings.Count(pp, "N-05: no flag/notification") != 2 {
		t.Fatalf("N-05: over/under flag+notify must sit behind the confirmation gate")
	}
}
