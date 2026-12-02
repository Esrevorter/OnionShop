package server

import "testing"

func TestUploadTotalBudget(t *testing.T) {
	if !withinUploadTotal(maxUploadSize) {
		t.Fatal("exactly the budget rejected")
	}
	if withinUploadTotal(maxUploadSize + 1) {
		t.Fatal("over-budget accepted")
	}
	if withinUploadTotal(5 * maxUploadBytes) {
		t.Fatal("five max-size files accepted; aggregate cap missing")
	}
}
