package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestGatePassIsBoundAndTamperEvident(t *testing.T) {
	tok := gateToken("sess-a", 1700000000000)
	if _, ok := gateVerify(tok, "sess-a"); !ok {
		t.Fatal("valid pass rejected")
	}
	if _, ok := gateVerify(tok, "sess-b"); ok {
		t.Fatal("pass accepted for a different session")
	}
	if _, ok := gateVerify("1700000000000.deadbeef", "sess-a"); ok {
		t.Fatal("forged MAC accepted")
	}
	if _, ok := gateVerify("garbage", "sess-a"); ok {
		t.Fatal("malformed pass accepted")
	}
}

func TestGateDwellIsEnforcedServerSide(t *testing.T) {
	now := time.UnixMilli(1700000100000)
	cases := []struct {
		age  time.Duration
		want bool
	}{
		{0, false}, {4999 * time.Millisecond, false}, {5 * time.Second, true},
		{9 * time.Minute, true}, {11 * time.Minute, false},
	}
	for _, c := range cases {
		if got := gateReady(now.Add(-c.age).UnixMilli(), now); got != c.want {
			t.Errorf("age %v: ready=%v want %v", c.age, got, c.want)
		}
	}
}

func TestGateOptInAndExemptions(t *testing.T) {
	t.Setenv("ONION_GATE", "")
	if gateEnabled() {
		t.Fatal("gate on by default")
	}
	t.Setenv("ONION_GATE", "1")
	sm := newTestSessions(t)
	a := &App{sm: sm}
	hit := false
	chain := sm.LoadAndSave(a.onionGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	})))
	for _, p := range []string{"/healthz", "/login", "/register", "/captcha/x", "/orders"} {
		hit = false
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if !hit {
			t.Errorf("anonymous %s was gated; only / should be", p)
		}
	}
	hit = false
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if hit || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="/gate"`) {
		t.Fatalf("anonymous / not served the interstitial: code=%d hit=%v", rec.Code, hit)
	}
	if strings.Contains(rec.Body.String(), "<script") {
		t.Fatal("interstitial contains JavaScript; CSP forbids it")
	}
}

// TestGateFlowPersistsPass drives the real middleware chain with a cookie jar:
// interstitial -> early refusal -> matured pass -> 303 -> index served. It uses
// a backdated pass so the five-second rule is exercised without sleeping.
func TestGateFlowPersistsPass(t *testing.T) {
	t.Setenv("ONION_GATE", "1")
	sm := newTestSessions(t)
	a := &App{sm: sm}
	mux := http.NewServeMux()
	mux.HandleFunc("/gate", a.handleGateContinue)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("MARKET"))
	})
	chain := sm.LoadAndSave(CSRFLoad(sm)(a.CSRFProtect()(a.onionGate(mux))))

	jar := map[string]string{}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body != "" {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		for k, v := range jar {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		for _, c := range rec.Result().Cookies() {
			if c.Value != "" {
				jar[c.Name] = c.Value
			}
		}
		return rec
	}

	first := do(http.MethodGet, "/", "")
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `name="gate_token"`) {
		t.Fatalf("interstitial not served: %d", first.Code)
	}
	csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(first.Body.String())
	if csrf == nil {
		t.Fatal("no CSRF token in interstitial")
	}
	sess := jar[SessionCookieName]
	if sess == "" {
		t.Fatal("no session cookie issued")
	}

	early := url.Values{"gate_token": {gateToken(sess, time.Now().UnixMilli())}, "csrf_token": {csrf[1]}}
	if rec := do(http.MethodPost, "/gate", early.Encode()); rec.Code != http.StatusSeeOther {
		if !strings.Contains(rec.Body.String(), "five seconds") {
			t.Fatalf("early pass: code=%d body lacks wait notice", rec.Code)
		}
	} else {
		t.Fatal("early pass accepted before the dwell elapsed")
	}

	matured := url.Values{"gate_token": {gateToken(sess, time.Now().Add(-6*time.Second).UnixMilli())}, "csrf_token": {csrf[1]}}
	rec := do(http.MethodPost, "/gate", matured.Encode())
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("matured pass refused: code=%d body=%q", rec.Code, rec.Body.String()[:min(240, rec.Body.Len())])
	}
	after := do(http.MethodGet, "/", "")
	if after.Body.String() != "MARKET" {
		t.Fatalf("session did not persist the pass; index still gated: %q", after.Body.String()[:min(160, after.Body.Len())])
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
