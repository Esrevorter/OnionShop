package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The PGP card must be ONE form with ONE friction widget: the account page
// previously drew the same challenge five times and split PGP into upload+clear
// forms, which read as unrelated tasks and prefilled the textarea with base64.
func TestPGPCardIsSingleFormSingleChallenge(t *testing.T) {
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "web", "templates", "page_account.html")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Skip("page_account.html not locatable")
	}
	m := regexp.MustCompile(`(?s)<h2>PGP Public Key</h2>(.*?)\n  </div>`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("PGP card not found")
	}
	card := m[1]
	if n := strings.Count(card, `{{template "friction" .}}`); n != 1 {
		t.Fatalf("PGP card renders %d challenges, want exactly 1", n)
	}
	if n := strings.Count(card, "<form"); n != 1 {
		t.Fatalf("PGP card has %d forms, want 1 (Remove uses formaction)", n)
	}
	if !strings.Contains(card, `formaction="/account/pgp/clear"`) {
		t.Fatal("Remove action must post via formaction on the single form")
	}
	if strings.Contains(card, `>{{.PGPPublicKey}}</textarea>`) {
		t.Fatal("textarea must not be prefilled with the stored key")
	}
}
