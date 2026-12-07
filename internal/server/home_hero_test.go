package server

import (
	"strings"
	"testing"
)

func TestHomeHeroCopy(t *testing.T) {
	out := renderPage(t, "page_home.html", map[string]interface{}{})
	for _, want := range []string{
		"No email. No scripts. No excuses.",
		"Shop like nobody's watching. Because nobody is.",
		"hero-points",
		"Monero escrow on every order",
		"Two rules of the road",
		"reviews grow slowly, like the good stuff",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("home hero missing %q", want)
		}
	}
}
