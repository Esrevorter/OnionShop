package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The figure must carry the fitting class and the stylesheet must define it,
// otherwise the amount reverts to overflowing its card.
func TestPaySummaryFitsItsCard(t *testing.T) {
	wd, _ := os.Getwd()
	root := ""
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		if _, err := os.Stat(filepath.Join(up, "web", "templates", "page_pay.html")); err == nil {
			root = up
			break
		}
	}
	if root == "" {
		t.Skip("web/ not locatable")
	}
	tpl, _ := os.ReadFile(filepath.Join(root, "web", "templates", "page_pay.html"))
	css, _ := os.ReadFile(filepath.Join(root, "web", "static", "shop.css"))
	if !strings.Contains(string(tpl), "pay-amount") {
		t.Fatal("outstanding figure lost its fitting class")
	}
	s := string(css)
	if !strings.Contains(s, ".pay-amount") {
		t.Fatal(".pay-amount used but undefined")
	}
	if !strings.Contains(s, "tabular-nums") {
		t.Error("figures should be tabular so digits align across refreshes")
	}
	// Scope the check to this rule: the stylesheet truncates other things
	// (titles), which is fine — a payment amount is not.
	amtRule := ""
	if i := strings.Index(s, ".pay-amount.pay-amount{"); i >= 0 {
		if j := strings.Index(s[i:], "}"); j > 0 {
			amtRule = s[i : i+j]
		}
	}
	if strings.Contains(amtRule, "text-overflow") || strings.Contains(amtRule, "overflow:hidden") {
		t.Error("a payment amount must never be ellipsised")
	}
}
