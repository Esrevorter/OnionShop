package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceExemptionsAndBypass(t *testing.T) {
	sm := newTestSessions(t)
	a := &App{sm: sm}
	maintenanceStore(maintenanceInfo{On: true, Message: "back soon", ETA: time.Now().Add(30 * time.Minute)})
	t.Cleanup(func() { maintenanceStore(maintenanceInfo{}) })
	hit := false
	chain := sm.LoadAndSave(a.maintenanceGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	})))
	for _, p := range []string{"/healthz", "/health", "/static/shop.css", "/captcha/x", "/login", "/auth/logout"} {
		hit = false
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if !hit {
			t.Errorf("%s blocked during maintenance; operators must still reach it", p)
		}
	}
	hit = false
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if hit || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("visitor not served maintenance: code=%d hit=%v", rec.Code, hit)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("503 without Retry-After invites hammering")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "maintenance") || strings.Contains(body, "<script") {
		t.Error("maintenance page missing copy or contains JavaScript")
	}
	if !strings.Contains(body, "back soon") {
		t.Error("operator message not rendered")
	}
}

func TestMaintenanceMessageIsEscaped(t *testing.T) {
	a := &App{}
	rec := httptest.NewRecorder()
	a.renderMaintenance(rec, maintenanceInfo{On: true, Message: `<script>alert(1)</script> & "hi"`})
	b := rec.Body.String()
	if strings.Contains(b, "<script>alert") {
		t.Fatal("operator message injected raw markup")
	}
	if !strings.Contains(b, "&lt;script&gt;") {
		t.Fatal("message not escaped as expected")
	}
}

func TestMaintenanceOffPassesThrough(t *testing.T) {
	sm := newTestSessions(t)
	a := &App{sm: sm}
	maintenanceStore(maintenanceInfo{On: false})
	hit := false
	chain := sm.LoadAndSave(a.maintenanceGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
	})))
	chain.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if !hit {
		t.Fatal("requests blocked while maintenance is off")
	}
}
