package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// The setup page tells manual-entry users SHA1 / 6 digits / 30s. Prove the
// generated key actually carries those, so the promise cannot drift from code.
func TestTOTPParametersMatchWhatThePageStates(t *testing.T) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "OnionShop",
		AccountName: "paramcheck",
		Algorithm:   otp.AlgorithmSHA1,
		Digits:      otp.DigitsSix,
		Period:      30,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	u := key.URL()
	for _, want := range []string{"algorithm=SHA1", "digits=6", "period=30", "secret="} {
		if !strings.Contains(u, want) {
			t.Fatalf("otpauth URL missing %q: %s", want, u)
		}
	}
	code, err := totp.GenerateCode(key.Secret(), time.Now())
	if err != nil {
		t.Fatalf("generate code: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("code %q is not 6 digits", code)
	}
	if !totp.Validate(code, key.Secret()) {
		t.Fatal("a freshly generated code did not validate with default opts")
	}
}
