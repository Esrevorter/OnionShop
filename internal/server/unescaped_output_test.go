package server

import (
	"regexp"
	"strings"
	"testing"
)

// Pins the two reviewed-safe escapes from the unescaped-output audit. The
// invariant is that no raw markup delimiter survives outside the wrapper span;
// escaped text may legitimately contain words like onerror= or img.
func TestInertURLEscapesEveryFragment(t *testing.T) {
	wrapper := regexp.MustCompile(`</?span[^>]*>`)
	for _, h := range []string{
		`<script>alert(1)</script>`,
		`"><img src=x onerror=alert(1)>`,
		`</span><script>alert(1)</script>`,
		`javascript:alert(1)`,
		`a'b"c<d>e`,
		`<b>x</b> & "y"`,
	} {
		out := string(inertURL(h))
		bare := wrapper.ReplaceAllString(out, "")
		if strings.ContainsAny(bare, `<>"'`) {
			t.Fatalf("raw markup delimiter survived for %q: %s", h, out)
		}
	}
}

// The invariant is the alphabet, not non-emptiness: an empty payload is still
// safe. A non-empty PNG must nevertheless produce a non-empty payload.
func TestQRDataURLIsBase64PNG(t *testing.T) {
	re := regexp.MustCompile(`^data:image/png;base64,[A-Za-z0-9+/=]*$`)
	prefix := len("data:image/png;base64,")
	for _, b := range [][]byte{[]byte(`"><script>alert(1)</script>`), {0, 1, 2, 255}, []byte("plain"), nil} {
		u := string(qrDataURL(b))
		if !re.MatchString(u) {
			t.Fatalf("qr data URL left the base64 alphabet: %q", u)
		}
		if len(b) > 0 && len(u) == prefix {
			t.Fatal("non-empty PNG produced an empty payload")
		}
	}
}
