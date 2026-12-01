package server

import "testing"

// The text alternative must never be on by default: the previous != "0" gate
// leaked answers in any deployment that forgot to set the variable.
func TestCaptchaTextAltIsOptIn(t *testing.T) {
	for _, v := range []string{"", "0", "true", "yes", "on"} {
		t.Setenv("CAPTCHA_TEXT_ALT", v)
		if captchaTextAlt() {
			t.Fatalf("CAPTCHA_TEXT_ALT=%q enabled the machine-readable answer", v)
		}
	}
	t.Setenv("CAPTCHA_TEXT_ALT", "1")
	if !captchaTextAlt() {
		t.Fatal("explicit opt-in did not enable the dev alternative")
	}
}
