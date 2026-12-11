package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// U-47: every admin config page must be reachable from exactly one hub, the
// nav must expose the four hub dropdowns plus a top-level Dashboard link, and
// the hub routes must actually be mounted (handler signature, not NotFound).
var hubPages = map[string][]string{
	"finance":    {"/admin/orders", "/admin/overpay", "/admin/withdrawals"},
	"security":   {"/admin/canary", "/admin/audit", "/admin/alerts", "/admin/users"},
	"operations": {"/admin/maintenance", "/admin/maintenance/preview", "/admin/categories", "/admin/settings", "/admin/vendors"},
	"support":    {"/admin/tickets", "/admin/disputes"},
}

var hrefRe = regexp.MustCompile(`href="(/admin[^"]*)"`)

func adminNavBlock(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../web/templates/layout.html")
	if err != nil {
		t.Skip("layout not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "{{if .IsAdmin}}")
	if i < 0 {
		t.Fatal("U-47: IsAdmin nav group missing")
	}
	j := strings.Index(s[i:], "<summary>Account</summary>")
	if j < 0 {
		t.Fatal("U-47: cannot bound IsAdmin nav group")
	}
	return s[i : i+j]
}

func TestFixme4U47HubRoutesMounted(t *testing.T) {
	a := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{})
	if err := a.buildTemplates("../../web/templates"); err != nil {
		t.Fatalf("buildTemplates: %v", err)
	}
	for hub := range hubPages {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/"+hub, nil))
		if rec.Code == http.StatusOK {
			t.Fatalf("U-47: /admin/%s served to anonymous — guard missing", hub)
		}
		if rec.Code == http.StatusNotFound || (rec.Code == http.StatusSeeOther && rec.Header().Get("Location") == "/") {
			t.Fatalf("U-47: /admin/%s not mounted (code=%d loc=%q)", hub, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestFixme4U47NavHubDropdowns(t *testing.T) {
	block := adminNavBlock(t)
	if strings.Contains(block, "<summary>Admin</summary>") {
		t.Fatal("U-47: flat Admin dropdown still present")
	}
	if !strings.Contains(block, `href="/admin"`) {
		t.Fatal("U-47: top-level Dashboard link missing from admin nav")
	}
	for hub, pages := range hubPages {
		i := strings.Index(block, "nav-hub-"+hub)
		if i < 0 {
			t.Fatalf("U-47: nav dropdown for %s missing", hub)
		}
		j := strings.Index(block[i:], "</details>")
		if j < 0 {
			t.Fatalf("U-47: %s dropdown not closed", hub)
		}
		seg := block[i : i+j]
		if !strings.Contains(seg, `href="/admin/`+hub+`"`) {
			t.Fatalf("U-47: %s dropdown lacks its hub overview link", hub)
		}
		for _, p := range pages {
			if !strings.Contains(seg, `href="`+p+`"`) {
				t.Fatalf("U-47: %s dropdown missing page %s", hub, p)
			}
		}
	}
}

func TestFixme4U47HubTemplateCoverage(t *testing.T) {
	hubPaths := map[string]bool{"/admin": true, "/admin/finance": true, "/admin/security": true, "/admin/operations": true, "/admin/support": true}
	seen := map[string]string{}
	for hub, pages := range hubPages {
		b, err := os.ReadFile("../../web/templates/page_admin_" + hub + ".html")
		if err != nil {
			t.Fatalf("U-47: hub template %s missing: %v", hub, err)
		}
		s := string(b)
		if !strings.HasPrefix(strings.TrimSpace(s), `{{template "layout" .}}`) {
			t.Fatalf("U-47: %s template must start with the layout include", hub)
		}
		got := map[string]bool{}
		for _, m := range hrefRe.FindAllStringSubmatch(s, -1) {
			if hubPaths[m[1]] {
				continue // sibling-hub footer navigation
			}
			got[m[1]] = true
			if prev, dup := seen[m[1]]; dup {
				t.Fatalf("U-47: %s claimed by both %s and %s", m[1], prev, hub)
			}
			seen[m[1]] = hub
		}
		for _, p := range pages {
			if !got[p] {
				t.Fatalf("U-47: %s hub page missing link to %s", hub, p)
			}
		}
		if len(got) != len(pages) {
			t.Fatalf("U-47: %s hub links unexpected pages: %v", hub, got)
		}
	}
}

func TestFixme4U47DashboardLinksHubs(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/page_admin_dashboard.html")
	if err != nil {
		t.Skip("dashboard template not reachable")
	}
	s := string(b)
	for hub := range hubPages {
		if !strings.Contains(s, `href="/admin/`+hub+`"`) {
			t.Fatalf("U-47: dashboard does not link the %s hub", hub)
		}
	}
}
