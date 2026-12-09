package server

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestFixme4U11SanitizedErr(t *testing.T) {
	e := sanitizedErr(errors.New("ERROR: column d.status does not exist (SQLSTATE 42703)"))
	if !strings.Contains(e.Error(), "d.status") {
		t.Fatalf("U-11: diagnostic class must survive: %v", e)
	}
	e = sanitizedErr(errors.New("dial postgres://user:secretpw@db:5432/x failed"))
	if strings.Contains(e.Error(), "secretpw") || !strings.Contains(e.Error(), "[redacted]") {
		t.Fatalf("U-11: credentials must be redacted: %v", e)
	}
	if sanitizedErr(nil) != nil {
		t.Fatalf("U-11: nil must stay nil")
	}
}

func TestFixme4U12RegeneratePlacement(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/page_account.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "backup-codes/regenerate")
	e := strings.Index(s, "{{else}}")
	end := strings.Index(s[e:], "{{end}}")
	if i < 0 || e < 0 || end < 0 {
		t.Fatalf("U-12: anchors missing")
	}
	if i < e+end {
		t.Fatalf("U-12: regenerate form must sit after the if/else, not inside the else branch")
	}
}
