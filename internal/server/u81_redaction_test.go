package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// U-81: sanitizedErr redacted only DB_PASSWORD, XMR_WALLET_RPC_PASSWORD and
// SESSION_HASH_KEY. The wallet FILE password, the redis password and the two
// unrotatable operator identities were not covered, so an error echoing them
// would reach journald verbatim (AGENTS.md §4: never log sensitive data).
//
// One error PER KEY on purpose: sanitizedErr truncates to 300 chars, so a single
// long error containing every sentinel would drop the later ones and the
// assertion would pass without any redaction at all.
func TestU81SanitizedErrRedactsEverySensitiveKey(t *testing.T) {
	keys := []string{
		"DB_PASSWORD",
		"XMR_WALLET_RPC_PASSWORD",
		"SESSION_HASH_KEY",
		"XMR_WALLET_PASSWORD",
		"REDIS_PASSWORD",
		"OWNER",
		"THEBACKUPOWNER",
		"PANIC_SENTENCE",
	}
	for i, k := range keys {
		sentinel := fmt.Sprintf("u81sentinel%dsecretvalue", i)
		t.Setenv(k, sentinel)
		got := sanitizedErr(errors.New("diagnostic-class boom " + sentinel)).Error()
		if strings.Contains(got, sentinel) {
			t.Fatalf("U-81: %s leaked into the sanitized error: %q", k, got)
		}
		if !strings.Contains(got, "diagnostic-class") {
			t.Fatalf("U-81: %s redaction destroyed the diagnostic class: %q", k, got)
		}
	}
	// A credential embedded in a URL must also be stripped.
	t.Setenv("REDIS_URL", "redis://u81user:u81urlpassword@redis:6379/0")
	got := sanitizedErr(errors.New("dial redis://u81user:u81urlpassword@redis:6379/0 failed")).Error()
	if strings.Contains(got, "u81urlpassword") {
		t.Fatalf("U-81: URL credential leaked: %q", got)
	}
}
