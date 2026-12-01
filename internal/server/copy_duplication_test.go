package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Intro copy must be rendered once. A page that hardcodes a lede the layout (or
// its handler) already renders shows the same sentence twice; parse-only checks
// pass because both copies are valid markup. This asserts against the source of
// every template so the duplication class fails at test time.
func TestNoDuplicatedIntroCopy(t *testing.T) {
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
	files, _ := filepath.Glob(filepath.Join(dir, "*.html"))
	if len(files) == 0 {
		t.Fatal("no templates found")
	}
	pBlock := regexp.MustCompile(`(?is)<p\b[^>]*>(.*?)</p>`)
	tag := regexp.MustCompile(`(?s)<[^>]+>`)
	ws := regexp.MustCompile(`\s+`)
	norm := func(s string) string {
		return strings.TrimSpace(ws.ReplaceAllString(tag.ReplaceAllString(s, " "), " "))
	}
	lb, _ := os.ReadFile(filepath.Join(dir, "layout.html"))
	layout := string(lb)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		src := string(b)
		ms := pBlock.FindAllStringSubmatchIndex(src, -1)
		for i := 1; i < len(ms); i++ {
			prev, cur := ms[i-1], ms[i]
			if strings.TrimSpace(src[prev[1]:cur[0]]) != "" {
				continue
			}
			a, bb := norm(src[prev[2]:prev[3]]), norm(src[cur[2]:cur[3]])
			if a == "" || strings.Contains(a, "{{") {
				continue
			}
			if a == bb {
				t.Errorf("%s: duplicated adjacent paragraph %q", filepath.Base(f), a)
			}
		}
		if filepath.Base(f) == "layout.html" {
			continue
		}
		for _, m := range pBlock.FindAllStringSubmatch(src, -1) {
			inner := strings.TrimSpace(m[1])
			if inner == "" || strings.Contains(inner, "{{") {
				continue
			}
			if strings.Contains(layout, inner) {
				t.Errorf("%s: paragraph already rendered by layout: %q", filepath.Base(f), norm(inner))
			}
		}
	}
}
