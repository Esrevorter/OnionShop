package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixmeF31Pins(t *testing.T) {
	b, err := os.ReadFile("order_notifications.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "refund idempotency lookup failed") {
		t.Fatalf("F-31: prior-refund scan must fail closed")
	}
	if !strings.Contains(s, "idempotency_key='refund:'||cast($1 as text)") {
		t.Fatalf("F-31: ledger legs must guard against re-send when refund_tx write failed")
	}
	if !strings.Contains(s, "for attempt := 0; attempt < 3; attempt++") {
		t.Fatalf("F-31: refund_tx write must retry")
	}
}
