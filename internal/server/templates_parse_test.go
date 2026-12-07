package server

import (
	"html/template"
	"path/filepath"
	"testing"
)

func TestTemplatesParse(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "web", "templates", "*.html"))
	if err != nil || len(files) == 0 {
		t.Fatalf("templates glob: %v (%d)", err, len(files))
	}
	if _, err := template.New("t").Funcs(templateFuncs).ParseGlob(filepath.Join("..", "..", "web", "templates", "*.html")); err != nil {
		t.Fatalf("template parse: %v", err)
	}
}
