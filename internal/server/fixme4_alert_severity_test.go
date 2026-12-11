package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// U-42: operator_alerts_severity_check allows only info/high/critical. An emit
// site inventing a severity silently loses its alert at the CHECK; pin the
// vocabulary at the source so that class of silence cannot recur.
func TestFixme4U42AlertSeverityVocabulary(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`alertf\("([a-z]+)"`)
	allowed := map[string]bool{"info": true, "high": true, "critical": true}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if !allowed[m[1]] {
				t.Fatalf("U-42: %s emits severity %q outside {info,high,critical}", f, m[1])
			}
		}
	}
}
