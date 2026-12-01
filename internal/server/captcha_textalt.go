package server

import (
	"log"
	"os"
	"sync"
)

// captchaTextAlt exposes the challenge answer as machine-readable text. OPT-IN
// (== "1") and intended for dev/test automation only: any machine-readable
// alternative defeats the human-proof step, so production must leave it unset.
// See docs/DECISIONS.md — a screen-reader alternative was deliberately declined.
var textAltWarn sync.Once

func captchaTextAlt() bool {
	on := os.Getenv("CAPTCHA_TEXT_ALT") == "1"
	if on {
		textAltWarn.Do(func() {
			log.Printf("captcha: TEXT ALTERNATIVE ENABLED — answers are machine-readable; dev/test only, never production")
		})
	}
	return on
}
