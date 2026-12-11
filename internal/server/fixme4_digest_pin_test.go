package server

import (
	"os"
	"strings"
	"testing"
)

// U-46: every external image must be digest-pinned in the compose source.
// Tag-only references drift silently under a mutable tag; the locally built
// app image is the only sanctioned exception. The resolved-config check in
// scripts/smoke.sh additionally catches env overrides (WALLET_RPC_IMAGE).
func TestFixme4U46ComposeDigestsPinned(t *testing.T) {
	b, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Skip("docker-compose.yml not reachable from test wd")
	}
	for _, line := range strings.Split(string(b), "\n") {
		l := strings.TrimSpace(line)
		if !strings.HasPrefix(l, "image:") {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(l, "image:"))
		if i := strings.Index(v, "#"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		v = strings.Trim(v, "\"")
		if v == "onionshop-app:local" {
			continue
		}
		if !strings.Contains(v, "@sha256:") {
			t.Fatalf("U-46: unpinned external image: %s", v)
		}
	}
}
