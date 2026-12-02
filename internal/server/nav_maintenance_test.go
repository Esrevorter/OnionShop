package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// baseData reads the session, so it must be driven underneath LoadAndSave — the
// same contract CSRFLoad and AbsoluteExpiry have. Calling it on a bare request
// panics with "no session data in context".
func TestBaseDataCarriesMaintenanceState(t *testing.T) {
	sm := newTestSessions(t)
	a := &App{sm: sm}
	t.Cleanup(func() { maintenanceStore(maintenanceInfo{}) })
	probe := func() bool {
		var on bool
		rec := httptest.NewRecorder()
		sm.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			on = a.baseData(r).MaintenanceOn
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return on
	}
	maintenanceStore(maintenanceInfo{On: true})
	if !probe() {
		t.Fatal("nav would show live while the site is paused")
	}
	maintenanceStore(maintenanceInfo{On: false})
	if probe() {
		t.Fatal("nav would show paused while the site is live")
	}
}

// The entry must live in the same dropdown as its siblings and reuse their
// classes, so it cannot drift into an unstyled or unreachable position.
func TestAdminNavHasMaintenanceEntry(t *testing.T) {
	wd, _ := os.Getwd()
	dir := ""
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		c := filepath.Join(up, "web", "templates")
		if _, err := os.Stat(filepath.Join(c, "layout.html")); err == nil {
			dir = c
			break
		}
	}
	if dir == "" {
		t.Skip("web/templates not locatable")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "layout.html"))
	s := string(b)
	if !strings.Contains(s, `href="/admin/maintenance"`) {
		t.Fatal("Admin dropdown has no Maintenance entry")
	}
	if strings.Count(s, `href="/admin/maintenance"`) != 1 {
		t.Fatal("duplicate Maintenance entries in the nav")
	}
	if !strings.Contains(s, `class="nav-dot"`) {
		t.Fatal("status dot missing")
	}
	css, _ := os.ReadFile(filepath.Join(filepath.Dir(dir), "static", "shop.css"))
	if !strings.Contains(string(css), ".nav-dot") {
		t.Fatal(".nav-dot used but not defined in shop.css")
	}
}
