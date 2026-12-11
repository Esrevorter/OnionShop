package server

import (
	"os"
	"strings"
	"testing"
	"time"
)

// U-45: the register path must not become a username-enumeration oracle.
// These pins fail on drift: friction reordered after the uniqueness touch,
// the timing floor removed, existence-revealing copy introduced, hashing moved
// after the create call (timing split), the bucket loosened, or a pre-check
// endpoint added. The live parity probe lives in the smoke/vet harness.
func registerSubmitBody(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Skip("auth_handlers.go not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "func (a *App) handleRegisterSubmit(")
	if i < 0 {
		t.Fatal("handleRegisterSubmit missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	if j < 0 {
		t.Fatal("cannot bound handleRegisterSubmit body")
	}
	return s[i : i+10+j]
}

func TestFixme4U45RegisterFrictionBeforeUniqueness(t *testing.T) {
	body := registerSubmitBody(t)
	fr := strings.Index(body, "requireFriction(")
	cr := strings.Index(body, "AuthCreateUser(")
	if fr < 0 || cr < 0 || fr > cr {
		t.Fatal("U-45: captcha/friction must run before the uniqueness touch")
	}
	hp := strings.Index(body, "HashPassword(")
	if hp < 0 || hp > cr {
		t.Fatal("U-45: hashing must run before create so taken/fresh pay equal cost")
	}
}

func TestFixme4U45RegisterTimingFloor(t *testing.T) {
	body := registerSubmitBody(t)
	if !strings.Contains(body, "enumEqualize") || !strings.Contains(body, "250*time.Millisecond") {
		t.Fatal("U-45: uniform 250ms timing floor removed from register")
	}
}

func TestFixme4U45RegisterCopyRevealsNothing(t *testing.T) {
	body := registerSubmitBody(t)
	if !strings.Contains(body, `fail("Could not create an account with these details.")`) {
		t.Fatal("U-45: create-failure branch must use the single generic copy")
	}
	for _, leak := range []string{"taken", "already", "exists", "available", "in use"} {
		if strings.Contains(strings.ToLower(body), leak) {
			t.Fatalf("U-45: existence-revealing word %q in register handler", leak)
		}
	}
	for _, f := range []string{"../../web/templates/page_register.html", "auth_handlers.go", "router.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.Contains(string(b), `"/register/`) {
			t.Fatalf("U-45: register sub-path endpoint (pre-check oracle?) in %s", f)
		}
	}
}

func TestFixme4U45RegisterBucketTight(t *testing.T) {
	b := DefaultBuckets()["register"]
	if b.Limit > 3 || b.Window < time.Hour {
		t.Fatalf("U-45: register bucket loosened: %d per %v", b.Limit, b.Window)
	}
}
