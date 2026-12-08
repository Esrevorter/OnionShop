package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixme2N02N03Pins(t *testing.T) {
	b, err := os.ReadFile("order_actions.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "pool.Exec(moneyCtx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status='in_escrow'`") {
		t.Fatalf("N-02: cancel status write must survive client disconnect")
	}
	d, err := os.ReadFile("dispute_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(d)
	if !strings.Contains(s, "dispute already resolved") || !strings.Contains(s, "order is not in a settleable state") {
		t.Fatalf("N-03: duplicate/terminal resolution must be refused before money moves")
	}
	if strings.Count(s, "AND status IN ('in_escrow','shipped','disputed')") != 2 {
		t.Fatalf("N-03: both settlement UPDATEs must be status-guarded")
	}
	if !strings.Contains(s, "for attempt := 0; attempt < 3; attempt++") {
		t.Fatalf("N-03: resolution record must retry after settlement")
	}
}
