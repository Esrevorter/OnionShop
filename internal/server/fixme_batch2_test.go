package server

import (
	"math"
	"os"
	"regexp"
	"strings"
	"testing"
)

func b2src(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFixmeBatch2Pins(t *testing.T) {
	ah := b2src(t, "auth_handlers.go")
	if strings.Contains(ah, "go StartOrderCron(context.Background()") || strings.Contains(ah, "go StartPaymentPoller(context.Background()") {
		t.Fatalf("F-12: pollers must use the lifecycle ctx")
	}
	if !strings.Contains(b2src(t, "router.go"), "appLifecycleCancel()") {
		t.Fatalf("F-12: Serve must cancel the lifecycle ctx")
	}
	bd := ah[strings.Index(ah, "func (a *App) baseData("):]
	bd = bd[:strings.Index(bd, "func (a *App) render(")]
	if strings.Count(bd, "(SELECT") < 7 || strings.Count(bd, "pool.QueryRow") != 1 {
		t.Fatalf("F-16: baseData must batch its lookups into one round trip")
	}
	if !strings.Contains(b2src(t, "router.go"), "production requires SESSION_HASH_KEY") {
		t.Fatalf("F-17: production must require SESSION_HASH_KEY")
	}
	if !strings.Contains(b2src(t, "gate.go"), "a.deps.RDB == nil") {
		t.Fatalf("F-17: production gate must require Redis for single-use burn")
	}
	if !regexp.MustCompile(`"mul": func\(a, b int64\) int64 \{\s*p := new\(big\.Int\)`).MatchString(ah) {
		t.Fatalf("F-19: mul must saturate")
	}
	if got := templateFuncs["mul"].(func(int64, int64) int64)(math.MaxInt64, 2); got != math.MaxInt64 {
		t.Fatalf("F-19: mul(MaxInt64,2) = %d, want saturation", got)
	}
}
