package server

import "os"

// captchaTextAlt exposes the challenge answer as machine-readable text. It is
// OPT-IN (== "1"): the previous != "0" default meant production leaked the
// answer to any bot unless someone remembered to set the variable. Dev/test and
// the rehearsal spider set it explicitly; production must leave it unset.
func captchaTextAlt() bool { return os.Getenv("CAPTCHA_TEXT_ALT") != "0" }
