package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// U-43: the canary surface must actually be mounted by the composed router.
// An unmounted route 303s an anonymous visitor to / (handleNotFound); a mounted
// handler answers with its own signature. /canary.txt with no published canary
// returns the handler's 404 "no canary published" — that body is the mount proof.
func TestFixme4U43CanaryRoutesMounted(t *testing.T) {
	a := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{})
	if err := a.buildTemplates("../../web/templates"); err != nil {
		t.Fatalf("buildTemplates: %v", err)
	}
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("U-43: /canary not mounted/served (code=%d)", rec.Code)
	}
	rec = httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canary.txt", nil))
	if rec.Code == http.StatusSeeOther {
		t.Fatal("U-43: /canary.txt not mounted (anonymous NotFound redirect)")
	}
	if rec.Code != http.StatusOK && !(rec.Code == http.StatusNotFound && strings.Contains(rec.Body.String(), "no canary published")) {
		t.Fatalf("U-43: /canary.txt unexpected response code=%d body=%q", rec.Code, rec.Body.String())
	}
}
