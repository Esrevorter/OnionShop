package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The admin template tested Status=="pending" while the schema uses 'requested',
// so Approve/Reject never rendered; and nothing posted status=paid, the only
// branch that broadcasts funds. Pin the template to the schema vocabulary and
// require a payout action to exist.
func TestWithdrawalAdminTemplateMatchesSchema(t *testing.T) {
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "web", "templates", "page_admin_withdrawals.html")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Skip("page_admin_withdrawals.html not locatable")
	}
	allowed := map[string]bool{"requested": true, "approved": true, "paid": true, "rejected": true}
	for _, m := range regexp.MustCompile(`eq \.Status "([a-z_]+)"`).FindAllStringSubmatch(src, -1) {
		if !allowed[m[1]] {
			t.Fatalf("template compares Status to %q which the CHECK constraint forbids", m[1])
		}
	}
	for _, want := range []string{`value="approved"`, `value="rejected"`, `value="paid"`} {
		if !regexp.MustCompile(regexp.QuoteMeta(want)).MatchString(src) {
			t.Fatalf("template has no action posting %s", want)
		}
	}
	if !regexp.MustCompile(`eq \.Status "requested"`).MatchString(src) {
		t.Fatal("review actions are not gated on the schema's initial status 'requested'")
	}
}
