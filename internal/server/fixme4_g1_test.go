package server

import "testing"

func TestFixme4U01U03Totals(t *testing.T) {
	ts := []incomingTransfer{
		{TxID: "old", Amount: 500, Confirmations: 10},
		{TxID: "new", Amount: 500, Confirmations: 0},
	}
	sum, minConf, _, found := observedTotals(ts)
	if !found || sum != 1000 || minConf != 0 {
		t.Fatalf("U-01: sum=%d minConf=%d found=%v, want 1000/0/true", sum, minConf, found)
	}
	if paidFromTotals(sum, minConf, 1000, 3) {
		t.Fatalf("U-01: unconfirmed leg must gate the sum")
	}
	ts[1].Confirmations = 3
	sum, minConf, _, _ = observedTotals(ts)
	if !paidFromTotals(sum, minConf, 1000, 3) {
		t.Fatalf("U-03: split payment at required depth must count as paid")
	}
	if paidFromTotals(999, 10, 1000, 3) {
		t.Fatalf("U-03: underpayment must not count as paid")
	}
	if _, _, _, found := observedTotals(nil); found {
		t.Fatalf("U-01: empty transfers must report not-found")
	}
}
