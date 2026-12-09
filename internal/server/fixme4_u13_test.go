package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixme4U13RecoveryCodesUI(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/page_account.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "{{range .BackupCodes}}") {
		t.Fatalf("U-13: show-once codes must actually render")
	}
	if !strings.Contains(s, "Recovery codes let you sign in once if you lose your PGP key") {
		t.Fatalf("U-13: purpose must be explained")
	}
	i := strings.Index(s, "backup-codes/regenerate")
	g := strings.LastIndex(s[:i], "{{if .PGP2FAEnabled}}")
	if g < 0 {
		t.Fatalf("U-13: regenerate must be gated on enrolment")
	}
	p, err := os.ReadFile("pgp_2fa_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p), "recovery codes belong to an enrolled PGP second factor") {
		t.Fatalf("U-13: handler must refuse without enrolment")
	}
}
