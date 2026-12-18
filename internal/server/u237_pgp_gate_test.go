package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// U-237: the live harness (TestPGPSecondFactorEnforced) solves the CAPTCHA from the
// sr-only TEXT affordance, which CAPTCHA_TEXT_ALT=0 removes in production AND CI — so
// it skips, and a skip is not coverage. This asserts the gate itself in-process, so it
// runs everywhere. It does NOT prove login sets the flag only after a verified PGP
// challenge; that remains the live test's unique value and is an OPEN gap while
// text-alt is off.
func u237Seed(t *testing.T, app *App, uid, role string, ok bool) map[string]string {
	t.Helper()
	seed := app.sm.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.sm.Put(r.Context(), userIDKey, uid)
		app.sm.Put(r.Context(), roleKey, role)
		app.sm.Put(r.Context(), createdKey, time.Now().UTC().Unix())
		if ok {
			app.sm.Put(r.Context(), "pgp_2fa_ok", true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	seed.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u237-seed", nil))
	out := map[string]string{}
	for _, ck := range rec.Result().Cookies() {
		out[ck.Name] = ck.Value
	}
	if len(out) == 0 {
		t.Fatal("U-237: session seeding produced no cookie")
	}
	return out
}

func u237Run(app *App, ck map[string]string, path string) *httptest.ResponseRecorder {
	h := app.sm.LoadAndSave(app.RequirePGP2FA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range ck {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPGPSecondFactorGateInProcess(t *testing.T) {
	recordLiveGate(t)
	app := routerWithoutRateLimitForTest(t, Config{SecureCookies: false}, Deps{})

	for _, role := range []string{"admin", "mod", "vendor"} {
		ck := u237Seed(t, app, "11111111-1111-1111-1111-111111111111", role, false)
		rec := u237Run(app, ck, "/admin/finance")
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/2fa/pgp" {
			t.Fatalf("U-237: %s WITHOUT the factor reached a privileged path: code=%d loc=%q",
				role, rec.Code, rec.Header().Get("Location"))
		}
		ckOK := u237Seed(t, app, "22222222-2222-2222-2222-222222222222", role, true)
		if rec := u237Run(app, ckOK, "/admin/finance"); rec.Code != http.StatusOK {
			t.Fatalf("U-237: %s WITH the factor was blocked: code=%d", role, rec.Code)
		}
	}
	// Customers are never forced.
	ckC := u237Seed(t, app, "33333333-3333-3333-3333-333333333333", "customer", false)
	if rec := u237Run(app, ckC, "/admin/finance"); rec.Code != http.StatusOK {
		t.Fatalf("U-237: customer was forced through 2FA: code=%d", rec.Code)
	}
	// The gate is not an auth check: anonymous passes through to the role guards.
	if rec := u237Run(app, nil, "/admin/finance"); rec.Code != http.StatusOK {
		t.Fatalf("U-237: anonymous was redirected by the 2FA gate: code=%d", rec.Code)
	}
	// Exempt paths must stay reachable, or the gate blocks its own remedy.
	ckE := u237Seed(t, app, "44444444-4444-4444-4444-444444444444", "admin", false)
	for _, p := range []string{"/account", "/account/2fa/pgp", "/logout"} {
		if rec := u237Run(app, ckE, p); rec.Code != http.StatusOK {
			t.Fatalf("U-237: exempt path %s blocked: code=%d", p, rec.Code)
		}
	}
	// The gate must actually be MOUNTED, not merely exist.
	b, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatalf("U-237: read router.go: %v", err)
	}
	if !strings.Contains(string(b), "r.Use(a.RequirePGP2FA)") {
		t.Fatal("U-237: RequirePGP2FA is not mounted in the router — the gate is dead code")
	}
}
