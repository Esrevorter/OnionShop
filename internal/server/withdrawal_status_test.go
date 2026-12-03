package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The withdrawal INSERT used 'pending', which withdrawals_status_check never
// allowed, so every withdrawal request failed with SQLSTATE 23514. Pin the
// literals in code to the schema's vocabulary so this cannot silently recur.
func TestWithdrawalStatusVocabularyMatchesSchema(t *testing.T) {
	allowed := map[string]bool{"requested": true, "approved": true, "paid": true, "rejected": true}
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "internal", "server", "catalog_store.go")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Skip("catalog_store.go not locatable")
	}
	for _, m := range regexp.MustCompile(`(?s)INSERT INTO withdrawals.{0,300}`).FindAllString(src, -1) {
		for _, lit := range regexp.MustCompile(`'([a-z_]+)'`).FindAllStringSubmatch(m, -1) {
			w := lit[1]
			if w == "liability" || w == "vendor" {
				continue
			}
			if !allowed[w] {
				t.Fatalf("withdrawal INSERT uses status %q which the CHECK constraint forbids", w)
			}
		}
	}
	if strings.Contains(src, "INSERT INTO withdrawals") && !strings.Contains(src, "'requested'") {
		t.Fatal("withdrawal INSERT no longer uses the schema's initial status 'requested'")
	}
}
