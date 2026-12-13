package server

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// U-74: ST1005 wants Go-convention error strings, but these two errors are shown
// verbatim to admins via fail(). The validator returns lowercase sentinels and
// categorySlugError restores the sentence-case UI copy. This pins BOTH halves:
// the sentinels stay lint-clean, and the user-visible text keeps its exact
// pre-U-74 wording (including the trailing period).
func TestFixme4U74SlugValidationCopyPreserved(t *testing.T) {
	for _, ok := range []string{"ab", "electronics", "a-1", "cat-2-sub"} {
		if err := validateCategorySlug(ok); err != nil {
			t.Fatalf("U-74: valid %q rejected: %v", ok, err)
		}
	}
	if err := validateCategorySlug("a"); !errors.Is(err, errSlugLength) {
		t.Fatalf("U-74: short slug must return errSlugLength, got %v", err)
	}
	if err := validateCategorySlug("AB"); !errors.Is(err, errSlugCharset) {
		t.Fatalf("U-74: uppercase slug must return errSlugCharset, got %v", err)
	}
	// The sentinels themselves must satisfy ST1005 (lowercase, no end punctuation).
	for _, e := range []error{errSlugLength, errSlugCharset} {
		s := e.Error()
		if s == "" || s[0] < 'a' || s[0] > 'z' {
			t.Fatalf("U-74: sentinel not lowercase-initial (ST1005): %q", s)
		}
		if strings.ContainsAny(s[len(s)-1:], ".!?\n") {
			t.Fatalf("U-74: sentinel ends with punctuation (ST1005): %q", s)
		}
	}
	const lenCopy = "Category slug must be 2-50 characters."
	const charCopy = "Slug can only contain lowercase letters, numbers, and hyphens."
	for _, c := range []struct {
		err  error
		want string
	}{
		{errSlugLength, lenCopy},
		{errSlugCharset, charCopy},
		{fmt.Errorf("wrapped: %w", errSlugLength), lenCopy},
		{fmt.Errorf("wrapped: %w", errSlugCharset), charCopy},
	} {
		if got := categorySlugError(c.err); got != c.want {
			t.Fatalf("U-74: UI copy drifted for %v:\n got %q\nwant %q", c.err, got, c.want)
		}
	}
	if got := categorySlugError(errors.New("boom")); got != "boom" {
		t.Fatalf("U-74: unknown errors must pass through verbatim, got %q", got)
	}
	// Both handlers must map, never display the raw sentinel.
	b, err := os.ReadFile("admin_handlers.go")
	if err != nil {
		t.Fatalf("U-74: read handler source: %v", err)
	}
	src := string(b)
	if n := strings.Count(src, "fail(categorySlugError(err))"); n != 2 {
		t.Fatalf("U-74: expected 2 mapped call sites, found %d", n)
	}
	if strings.Contains(src, "validateCategorySlug(slug); err != nil {\n\t\tfail(err.Error())") {
		t.Fatal("U-74: a handler still displays the raw sentinel error")
	}
}
