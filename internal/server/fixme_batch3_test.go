package server

import (
	"os"
	"strings"
	"testing"
)

func b3src(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFixmeBatch3Pins(t *testing.T) {
	oa := b3src(t, "overpay_admin.go")
	if !strings.Contains(oa, "status='failed' AND reason='broadcast_error' AND COALESCE(tx_hash,'')=''") {
		t.Fatalf("F-24: admin approve must not resurrect money-sent failures")
	}
	op := b3src(t, "overpay_store.go")
	if !strings.Contains(op, "confNeeded = cfg.ConfirmationsFor(excess)") {
		t.Fatalf("F-23: accumulate must gate on gross excess confirmations")
	}
	m := b3src(t, "maintenance.go")
	if !strings.Contains(m, "onceMaintenanceLoop.Do") || !strings.Contains(m, "case <-ctx.Done():") {
		t.Fatalf("F-28/29: maintenanceLoop must be once-guarded and lifecycle-bound")
	}
	if !strings.Contains(b3src(t, "money_invariants.go"), "money invariant query failed") {
		t.Fatalf("F-30: monitor query errors must be logged")
	}
	for _, f := range []string{"overpay_vendor.go", "overpay_admin.go"} {
		s := b3src(t, f)
		if strings.Contains(s, "_, _ = pool.Exec") || strings.Contains(s, "_, _ = rand.Read") {
			t.Fatalf("F-25/26/27: %s still ignores a write/CSPRNG error", f)
		}
	}
}
