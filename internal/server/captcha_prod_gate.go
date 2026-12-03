package server

// Machine-readable CAPTCHA answers remove the human-proof step from every form,
// including login and withdrawal. The compose default once enabled them while
// APP_ENV=production, so a warning log was the only thing standing between a
// rehearsal convenience and a mainnet deployment with no human verification.
//
// Nettype is the ground truth for "real money": refuse to start if the text
// alternative is enabled against a mainnet daemon. A testnet rehearsal stack is
// unaffected.

import (
	"context"
	"log"
	"os"
	"strings"
	"time"
)

// AssertCaptchaSafeForNetwork must be called during startup.
func AssertCaptchaSafeForNetwork() {
	alt := strings.TrimSpace(os.Getenv("CAPTCHA_TEXT_ALT"))
	on := alt == "1" || strings.EqualFold(alt, "true") || strings.EqualFold(alt, "yes")
	if !on {
		return
	}
	// The daemon may still be coming up; retry briefly before deciding.
	var net string
	for i := 0; i < 10; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		n, err := DaemonNettype(ctx)
		cancel()
		if err == nil && n != "" {
			net = n
			break
		}
		time.Sleep(3 * time.Second)
	}
	switch net {
	case "mainnet":
		log.Fatalf("REFUSING TO START: CAPTCHA_TEXT_ALT is enabled against a MAINNET daemon. " +
			"Machine-readable CAPTCHA answers defeat human verification on login, withdrawal and checkout. " +
			"Set CAPTCHA_TEXT_ALT=0.")
	case "":
		log.Printf("WARNING: CAPTCHA_TEXT_ALT is enabled and the daemon nettype could not be verified. " +
			"If this is mainnet, shut down and set CAPTCHA_TEXT_ALT=0.")
	default:
		log.Printf("captcha: text alternative enabled on %s (rehearsal only)", net)
	}
}
