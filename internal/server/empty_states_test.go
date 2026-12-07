package server

import (
	"bytes"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func renderPage(t *testing.T, page string, extra map[string]interface{}) string {
	t.Helper()
	dir := filepath.Join("..", "..", "web", "templates")
	all, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	files := []string{filepath.Join(dir, "layout.html")}
	for _, f := range all {
		b := filepath.Base(f)
		if b == "layout.html" || strings.HasPrefix(b, "page_") {
			continue
		}
		files = append(files, f)
	}
	files = append(files, filepath.Join(dir, page))
	tpl, err := template.New(page).Funcs(templateFuncs).ParseFiles(files...)
	if err != nil {
		t.Fatalf("parse %s: %v", page, err)
	}
	src, _ := os.ReadFile(filepath.Join(dir, page))
	data := map[string]interface{}{
		"CsrfToken": "t", "IsSignedIn": false, "IsAuthenticated": false,
		"IsAdmin": false, "IsVendor": false, "PersonalPhrase": "",
		"PreferredCurrency": "USD", "MaintenanceOn": false, "HoneypotHidden": true,
		"MessagesUnread": int64(0), "DisputesOpen": int64(0), "FxNote": "",
		"MyTier":           map[string]interface{}{"Level": 0, "Name": ""},
		"ShipsFromOptions": []string{}, "Error": "", "Flash": "",
		"Products": []interface{}{}, "Categories": []interface{}{}, "TopVendors": []interface{}{},
	}
	for _, m := range regexp.MustCompile(`\{\{\.(\w+)`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := data[m[1]]; !ok {
			data[m[1]] = ""
		}
	}
	for k, v := range extra {
		data[k] = v
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute %s: %v", page, err)
	}
	return buf.String()
}

func TestEmptyCatalogStates(t *testing.T) {
	for _, page := range []string{"page_catalog_home.html", "page_category.html", "page_search.html"} {
		fresh := renderPage(t, page, map[string]interface{}{"CategoryName": "Test", "Total": 0, "Offset": 0, "NextOffset": 0, "PrevOffset": 0})
		if !strings.Contains(fresh, "empty-state") || !strings.Contains(fresh, "brand new") || !strings.Contains(fresh, "/vendor/apply") {
			t.Fatalf("%s fresh marketplace must show helpful empty state with vendor CTA", page)
		}
		withCats := renderPage(t, page, map[string]interface{}{
			"CategoryName": "Test", "Total": 0, "Offset": 0, "NextOffset": 0, "PrevOffset": 0,
			"Categories": []interface{}{map[string]interface{}{"Slug": "x", "Name": "X"}},
		})
		if !strings.Contains(withCats, "Nothing in this basket") || !strings.Contains(withCats, "/category/x") {
			t.Fatalf("%s with categories must offer category chips", page)
		}
		if strings.Contains(withCats, `class="product-grid"`) {
			t.Fatalf("%s zero listings must not render a bare grid", page)
		}
	}
}
