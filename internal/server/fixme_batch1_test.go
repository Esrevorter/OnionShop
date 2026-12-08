package server

import (
	"os"
	"regexp"
	"testing"
)

func b1src(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFixmeBatch1Pins(t *testing.T) {
	ck := b1src(t, "checkout_handlers.go")
	if !regexp.MustCompile(`if qerr != nil \{[^}]*rollbackCheckout\(ctx, pool, checkoutRef, decremented\)`).MatchString(ck) {
		t.Fatalf("F-05: order_items query error must roll back the checkout")
	}
	if !regexp.MustCompile(`Scan\(&reserved\); \w+ != nil`).MatchString(b1src(t, "withdrawal_handlers.go")) {
		t.Fatalf("F-07: reserved-sum scan error must fail closed")
	}
	if !regexp.MustCompile(`Scan\(&disputeCount\); \w+ != nil`).MatchString(b1src(t, "order_cron.go")) {
		t.Fatalf("F-09: dispute-count scan error must skip auto-release")
	}
	if !regexp.MustCompile(`paid_at = CASE WHEN \$1 = 'in_escrow' THEN COALESCE\(paid_at, now\(\)\)`).MatchString(b1src(t, "payment_poller.go")) {
		t.Fatalf("F-11: confirmed payment must stamp paid_at")
	}
	if !regexp.MustCompile(`if tx == "" \{`).MatchString(b1src(t, "vendor_fee.go")) {
		t.Fatalf("F-15: paid-with-empty-tx must be rejected")
	}
}
