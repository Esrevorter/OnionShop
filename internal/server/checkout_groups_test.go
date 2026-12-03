package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Regression guard: the checkout failure path must populate VendorGroups, or a
// failed CAPTCHA silently removes every shipping radio and blocks re-submission.
func TestCheckoutFailurePathPopulatesVendorGroups(t *testing.T) {
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "internal", "server", "checkout_handlers.go")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Skip("checkout_handlers.go not locatable")
	}
	m := regexp.MustCompile(`(?s)fail := func\(msg string\) \{(.*?)\n\t\}`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("fail closure not found")
	}
	if !strings.Contains(m[1], "VendorGroups") {
		t.Fatal("fail() does not populate VendorGroups; shipping radios would vanish on a failed CAPTCHA")
	}
	if !strings.Contains(src, "func (a *App) checkoutGroups(") {
		t.Fatal("shared group builder missing; GET and failure path can drift apart again")
	}
}
