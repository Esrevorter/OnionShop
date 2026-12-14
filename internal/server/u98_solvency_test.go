package server

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// U-98: solvency must distinguish "balance unknown" from "balance zero". Conflating
// them produced five days of false critical alerts (U-97). Exhaustive, no I/O, so CI
// always runs it.
func TestU98SolvencyOutcome(t *testing.T) {
	boom := errors.New("get_balance: rpc error -13: No wallet file")
	cases := []struct {
		name string
		owed int64
		bal  int64
		err  error
		want string
	}{
		{"nothing owed", 0, 0, nil, "ok"},
		{"nothing owed, unreadable", 0, 0, boom, "ok"},
		{"negative owed", -1, 0, nil, "ok"},
		{"unreadable with obligations", 4502975850000, 0, boom, "unverified"},
		{"unreadable must not read as zero", 1, 0, boom, "unverified"},
		{"genuine shortfall", 4502975850000, 1, nil, "shortfall"},
		{"exact cover", 100, 100, nil, "ok"},
		{"surplus", 100, 2086934973874329380, nil, "ok"},
	}
	for _, c := range cases {
		if got := solvencyOutcome(c.owed, c.bal, c.err); got != c.want {
			t.Fatalf("U-98: %s => %q, want %q", c.name, got, c.want)
		}
	}
	if solvencyOutcome(1, 0, boom) == solvencyOutcome(1, 0, nil) {
		t.Fatal("U-98: unknown and shortfall are indistinguishable — the original defect is back")
	}
}

// Source pin: the check must use the classifier, the deduped unverified alert, and the
// injected self-healing source — not a bare walletPost that cannot open a closed wallet.
func TestU98SolvencyWiringPinned(t *testing.T) {
	b, err := os.ReadFile("money_invariants.go")
	if err != nil {
		t.Fatalf("U-98: read source: %v", err)
	}
	s := string(b)
	i := strings.Index(s, "func checkMoneyInvariants(")
	if i < 0 {
		t.Fatal("U-98: checkMoneyInvariants not found")
	}
	j := strings.Index(s[i:], "\n}\n")
	body := s[i : i+j]
	for _, need := range []string{
		"unlocked func(context.Context) (int64, error)",
		"solvencyOutcome(owed, bal, berr)",
		`alertOnce("high", "money", "solvency-unverified"`,
	} {
		if !strings.Contains(body, need) {
			t.Fatalf("U-98: checkMoneyInvariants missing %q", need)
		}
	}
	if strings.Contains(body, `walletPost(ctx, "get_balance"`) {
		t.Fatal("U-98: solvency still reads via bare walletPost (no self-heal)")
	}
	if !strings.Contains(s, "checkMoneyInvariants(ctx, pool, unlocked)") {
		t.Fatal("U-98: monitor does not pass the balance source through")
	}
	w, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Fatalf("U-98: read wiring: %v", err)
	}
	if !strings.Contains(string(w), "StartIntegrityMonitor(ctx, pool, NewMoneroProvider().GetBalance)") {
		t.Fatal("U-98: background workers do not inject the self-healing balance source")
	}
}
