package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUICopyCurrent(t *testing.T) {
	dir := filepath.Join("..", "..", "web", "templates")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("templates dir: %v", err)
	}
	stale := []string{"flagged for manual review", "do not ship yet"}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		low := strings.ToLower(string(b))
		for _, s := range stale {
			if strings.Contains(low, s) {
				t.Fatalf("%s contains stale copy %q", e.Name(), s)
			}
		}
	}
}
