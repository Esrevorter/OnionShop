package server

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Templates must EXECUTE, not just parse. A field referenced inside a range over
// the wrong struct (product reputation on TopVendorRow, say) parses cleanly and
// then 500s every request — including anonymous ones. This renders the catalog
// surfaces with populated slices so that class of defect fails at test time.
func TestCatalogTemplatesExecuteWithReputation(t *testing.T) {
	wd, _ := os.Getwd()
	dir := ""
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		cand := filepath.Join(up, "web", "templates")
		if _, err := os.Stat(filepath.Join(cand, "layout.html")); err == nil {
			dir = cand
			break
		}
	}
	if dir == "" {
		t.Skip("web/templates not locatable from test working directory")
	}
	a := &App{}
	if err := a.buildTemplates(dir); err != nil {
		t.Fatalf("buildTemplates: %v", err)
	}
	data := CatalogData{
		TopVendors: []TopVendorRow{{}},
		Products:   []StorefrontProduct{{}},
		Product:    &StorefrontProduct{},
	}
	for _, name := range []string{"catalog_home", "search", "category", "shop", "product"} {
		tpl := a.templates[name]
		if tpl == nil {
			t.Fatalf("template %q missing", name)
		}
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
			t.Fatalf("execute %q: %v", name, err)
		}
	}
}
