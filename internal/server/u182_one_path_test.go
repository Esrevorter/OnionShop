package server

import (
	"os"
	"strings"
	"testing"
)

// U-182: exactly ONE payout money path. If a future change re-inlines SendTransaction
// or the ledger post into the handler (or a cron), this fails.
func TestU182HandlerDelegatesToOnePayoutPath(t *testing.T) {
	h, err := os.ReadFile("withdrawal_handlers.go")
	if err != nil {
		t.Fatalf("read handler: %v", err)
	}
	if !strings.Contains(string(h), "switch executePayout(") {
		t.Fatal("U-182: the handler no longer delegates to executePayout")
	}
	for _, forbidden := range []string{"SendTransaction(", "RecordLedgerTx("} {
		if strings.Contains(string(h), forbidden) {
			t.Fatalf("U-182: %s re-appeared in the handler - a second money path", forbidden)
		}
	}
	pe, err := os.ReadFile("payout_execute.go")
	if err != nil {
		t.Fatalf("read money path: %v", err)
	}
	for _, required := range []string{"SendTransaction(", "RecordLedgerTx(", "context.Background()"} {
		if !strings.Contains(string(pe), required) {
			t.Fatalf("U-182: %s missing from the single money path", required)
		}
	}
}
