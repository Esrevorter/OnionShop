package server

import (
	"os"
	"testing"
)

// U-55: the console must distinguish unset from configured-but-unreadable.
// The v6-key episode proved the conflation sends operators chasing the wrong
// fault; the parse error must be logged, not swallowed into "not configured".
func TestFixme4U55CanaryPinState(t *testing.T) {
	old, had := os.LookupEnv("CANARY_PGP_PUBKEY")
	defer func() {
		if had {
			_ = os.Setenv("CANARY_PGP_PUBKEY", old)
		} else {
			_ = os.Unsetenv("CANARY_PGP_PUBKEY")
		}
	}()
	_ = os.Unsetenv("CANARY_PGP_PUBKEY")
	if fpr, unreadable := canaryFingerprint(); fpr != "" || unreadable {
		t.Fatalf("U-55: unset must be (\"\", false), got (%q, %v)", fpr, unreadable)
	}
	_ = os.Setenv("CANARY_PGP_PUBKEY", "bm90IGEga2V5") // base64 of "not a key"
	if fpr, unreadable := canaryFingerprint(); fpr != "" || !unreadable {
		t.Fatalf("U-55: unreadable pin must be (\"\", true), got (%q, %v)", fpr, unreadable)
	}
}
