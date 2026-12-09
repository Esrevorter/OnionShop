package server

import (
	"os"
	"strings"
	"testing"
)

func f3src(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFixme3ABPins(t *testing.T) {
	ah := f3src(t, "auth_handlers.go")
	if !strings.Contains(ah, "a.sm.Pop(r.Context(), \"backup_codes_show\").(type)") || !strings.Contains(ah, "case []string:") {
		t.Fatalf("T-01: raw codes must be popped (shown once)")
	}
	if strings.Contains(ah, "data.BackupCodes = strings.Split(u.BackupCodes") {
		t.Fatalf("T-01: stored hashes must never be rendered as codes")
	}
	if !strings.Contains(ah, "backup-codes/regenerate") {
		t.Fatalf("T-01: regenerate route missing")
	}
	pg := f3src(t, "pgp_2fa_handlers.go")
	if !strings.Contains(pg, "T-02: step-up re-authentication") || !strings.Contains(pg, "func (a *App) handleBackupCodesRegenerate") {
		t.Fatalf("T-02/T-01: step-up / regenerate handler missing")
	}
	if !strings.Contains(f3src(t, "account_security.go"), "ValidatePasswordStrength(nw)") {
		t.Fatalf("T-03/T-09: password change must reuse the register validator")
	}
	if !strings.Contains(f3src(t, "admin_session_handlers.go"), "\"sessions.kill\"") {
		t.Fatalf("T-04: session kill must be audited")
	}
	if !strings.Contains(f3src(t, "password.go"), "th < 1") {
		t.Fatalf("T-05: negative threads must be rejected")
	}
	if _, _, err := decodeArgon("argon2id$v=19$3,65536,-1,32$c2FsdHNhbHQ$c2FsdHNhbHRzYWx0"); err == nil {
		t.Fatalf("T-05: negative-thread record accepted")
	}
	if !strings.Contains(f3src(t, "admin_handlers.go"), "ALERT: admin ban session kill failed") {
		t.Fatalf("T-06: ban invalidation must retry and ALERT")
	}
}
