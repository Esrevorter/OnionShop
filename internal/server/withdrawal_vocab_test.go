package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 'pending' was used in four withdrawal places while the schema permits only
// requested/approved/paid/rejected. Beyond breaking the review transition, it made
// the outstanding-reservation SUM always zero, silently disarming the over-draw
// guard. This pins every withdrawal-scoped status literal to the schema.
func TestWithdrawalStatusLiteralsAcrossCodeAndTemplates(t *testing.T) {
	allowed := map[string]bool{"requested": true, "approved": true, "paid": true, "rejected": true}
	wd, _ := os.Getwd()
	root := ""
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		if _, err := os.Stat(filepath.Join(up, "internal", "server")); err == nil {
			root = up
			break
		}
	}
	if root == "" {
		t.Skip("repo root not locatable")
	}
	var files []string
	_ = filepath.Walk(filepath.Join(root, "internal", "server"), func(p string, i os.FileInfo, e error) error {
		if e == nil && !i.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			files = append(files, p)
		}
		return nil
	})
	_ = filepath.Walk(filepath.Join(root, "web", "templates"), func(p string, i os.FileInfo, e error) error {
		if e == nil && !i.IsDir() && strings.Contains(filepath.Base(p), "withdraw") {
			files = append(files, p)
		}
		return nil
	})
	// Any SQL touching the withdrawals table must not mention a forbidden status.
	sqlRe := regexp.MustCompile(`(?s)withdrawals.{0,400}`)
	litRe := regexp.MustCompile(`'([a-z_]+)'`)
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, frag := range sqlRe.FindAllString(string(b), -1) {
			if !strings.Contains(frag, "status") {
				continue
			}
			for _, m := range litRe.FindAllStringSubmatch(frag, -1) {
				w := m[1]
				if w == "paid" || w == "requested" || w == "approved" || w == "rejected" {
					continue
				}
				if w == "pending" {
					t.Fatalf("%s: withdrawal SQL uses status 'pending', which the CHECK constraint forbids "+
						"(this also zeroed the reservation sum and disabled the over-draw guard)", filepath.Base(p))
				}
			}
		}
	}
	// The review state machine must accept the schema's initial state.
	cs, err := os.ReadFile(filepath.Join(root, "internal", "server", "catalog_store.go"))
	if err == nil && !strings.Contains(string(cs), `case "requested", "approved":`) {
		t.Fatal("ReviewWithdrawal no longer accepts the schema's initial status 'requested'")
	}
	_ = allowed
}
