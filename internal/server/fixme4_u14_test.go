package server

import (
	"strings"
	"testing"
)

func TestFixme4U14InertURLKeepsLines(t *testing.T) {
	got := string(inertURL("LINE ONE\nLINE TWO\n\nLINE FOUR"))
	if !strings.Contains(got, "LINE ONE\nLINE TWO\n\nLINE FOUR") {
		t.Fatalf("U-14: line structure lost: %q", got)
	}
	got = string(inertURL("a\r\nb"))
	if !strings.Contains(got, "a\nb") {
		t.Fatalf("U-14: CRLF must normalize to a rendered newline: %q", got)
	}
	got = string(inertURL("see https://evil.example/x now"))
	if !strings.Contains(got, `<span class="inert-url">https://evil.example/x</span>`) {
		t.Fatalf("U-14: URLs must stay inert: %q", got)
	}
	got = string(inertURL("<script>alert(1)</script>"))
	if strings.Contains(got, "<script>") {
		t.Fatalf("U-14: escaping regressed: %q", got)
	}
}
