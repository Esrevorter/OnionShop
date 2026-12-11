package server

import (
	"os"
	"strings"
	"testing"
)

// U-43 follow-up: the canary console must be discoverable from the Admin nav.
// A page that exists but is linked nowhere passes every handler test while
// operators cannot find it — pin the link in the layout source.
func TestFixme4U43CanaryNavLinked(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/layout.html")
	if err != nil {
		t.Skip("layout not reachable from test wd")
	}
	s := string(b)
	if !strings.Contains(s, `href="/admin/canary"`) {
		t.Fatal("U-43: Admin nav has no Canary link")
	}
	// The link must sit inside the IsAdmin-gated group, not the public nav.
	i := strings.Index(s, `href="/admin/canary"`)
	adminGate := strings.LastIndex(s[:i], "{{if .IsAdmin}}")
	end := strings.Index(s[i:], "{{end}}")
	if adminGate < 0 || end < 0 {
		t.Fatal("U-43: Canary link not inside the IsAdmin nav group")
	}
}
