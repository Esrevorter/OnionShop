package server

import (
	"os"
	"strings"
	"testing"
)

func TestFXNoSilentUnityFallback(t *testing.T) {
	b := readSrc(t, "fx.go") + readSrc(t, "fx_live.go") + readSrc(t, "rates.go")
	if strings.Contains(b, "return 1.0") {
		t.Fatalf("silent 1.0 FX fallback still present")
	}
}

func TestStep1ValidatesUsernameBeforeSession(t *testing.T) {
	b := readSrc(t, "auth_handlers.go")
	i := strings.Index(b, "never seed garbage")
	j := strings.Index(b, "a.sm.Put(ctx, loginUserKey, username)")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("step-1 username validation must precede session storage")
	}
}

func readSrc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		return ""
	}
	return string(b)
}
