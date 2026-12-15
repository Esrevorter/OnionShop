package server

// Privileged-role second-factor gate. MOUNTED and enforced: admin/mod/vendor must
// have the session's pgp_2fa_ok flag (set by login after a solved challenge) or
// they are redirected to enrolment. U-125 corrected this header, which still
// claimed the gate was defined-but-unmounted while it was in fact live.

import (
	"net/http"
	"strings"
)

// pgp2faRequiredRoles are the roles for which a second factor is mandatory.
// Customers may opt in but are never forced.
var pgp2faRequiredRoles = map[string]bool{"admin": true, "mod": true, "vendor": true}

// pgp2faGateExempt lists paths a privileged user must still reach while not
// enrolled — otherwise the gate would block the very page that resolves it.
var pgp2faGateExemptExact = map[string]bool{
	"/account":         true,
	"/account/2fa/pgp": true,
	"/account/pgp":     true,
	"/logout":          true,
	"/help":            true,
	"/pgp":             true,
	"/currency/set":    true,
}

// Prefix exemptions are narrow: "/account" as a PREFIX would also exempt
// /account/2fa/disable, letting a privileged user drop the requirement.
// /captcha/ MUST be exempt: the enrolment page itself renders a challenge image.
// Gating it returned HTML in place of a PNG, so a privileged unenrolled account
// could never solve the challenge required to enrol — a deadlock.
var pgp2faGateExemptPrefix = []string{"/static/", "/captcha/"}

func pgp2faPathExempt(p string) bool {
	if pgp2faGateExemptExact[p] {
		return true
	}
	for _, e := range pgp2faGateExemptPrefix {
		if strings.HasPrefix(p, e) {
			return true
		}
	}
	return false
}

// RequirePGP2FA forces privileged accounts without an enrolled factor to the
// enrolment page. It reads the factor flag from the session, which login sets.
func (a *App) RequirePGP2FA(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if CurrentUserID(ctx, a.sm) == "" {
			next.ServeHTTP(w, r)
			return
		}
		if !pgp2faRequiredRoles[CurrentRole(ctx, a.sm)] || pgp2faPathExempt(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if a.sm.GetBool(ctx, "pgp_2fa_ok") {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, "/account/2fa/pgp", http.StatusSeeOther)
	})
}
