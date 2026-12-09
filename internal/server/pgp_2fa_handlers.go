package server

// PGP second-factor enrolment. The user proves possession of the private key by
// decrypting a challenge sealed to their stored PUBLIC key. Additive surface:
// login and the role gate are wired in a later pass, so nothing here can lock
// anyone out.

import (
	"context"
	"crypto/rand"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgp2faEnrolTTL bounds a challenge. Server-side only: the client clock is never
// consulted, which is the point of replacing TOTP.
const pgp2faEnrolTTL = 10 * time.Minute

const (
	pgp2faEnrolChallengeKey = "pgp2fa_enrol_challenge"
	pgp2faEnrolIssuedKey    = "pgp2fa_enrol_issued"

	pgp2faLoginChallengeKey = "pgp2fa_login_challenge"
	pgp2faLoginIssuedKey    = "pgp2fa_login_issued"
)

// pgp2faChallengeFresh reports whether an issued-at unix second is within the
// TTL. Missing issuance or a future timestamp is always stale.
func pgp2faChallengeFresh(issued, now int64) bool {
	if issued <= 0 {
		return false
	}
	d := now - issued
	return d >= 0 && d < int64(pgp2faEnrolTTL/time.Second)
}

// PGP2FAEnrolData renders the enrolment page.
type PGP2FAEnrolData struct {
	AuthData
	Sealed  string
	HasKey  bool
	Enabled bool
}

func (a *App) pgp2faUserKey(ctx context.Context, pool *pgxpool.Pool, uid pgtype.UUID) string {
	var k string
	_ = pool.QueryRow(ctx, `SELECT COALESCE(pgp_public_key,'') FROM users WHERE id=$1`, uid).Scan(&k)
	return k
}

func (a *App) handlePGP2FAEnrolForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	pg, ok := a.auth.(*PGAuthStore)
	if !ok {
		writeGenericError(w)
		return
	}
	u, err := a.auth.AuthUserByID(ctx, *uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	data := PGP2FAEnrolData{AuthData: a.baseData(r), Enabled: u.PGP2FAEnabled}
	key := a.pgp2faUserKey(ctx, pg.pool, *uid)
	data.HasKey = key != ""
	if data.HasKey {
		ch, cerr := newPGPChallenge()
		if cerr != nil {
			writeGenericError(w)
			return
		}
		sealed, serr := sealPGPChallenge(key, ch)
		if serr != nil {
			data.Error = "your stored key cannot be encrypted to; upload a key with an encryption subkey"
		} else {
			a.sm.Put(ctx, pgp2faEnrolChallengeKey, ch)
			a.sm.Put(ctx, pgp2faEnrolIssuedKey, strconv.FormatInt(time.Now().Unix(), 10))
			data.Sealed = sealed
		}
	}
	if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "pgp2fa_enrol", http.StatusOK, data)
}

func (a *App) handlePGP2FAEnrolSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	pg, ok := a.auth.(*PGAuthStore)
	if !ok {
		writeGenericError(w)
		return
	}
	fail := func(msg string) {
		data := PGP2FAEnrolData{AuthData: a.baseData(r)}
		data.Error = msg
		key := a.pgp2faUserKey(ctx, pg.pool, *uid)
		data.HasKey = key != ""
		if ch := a.sm.GetString(ctx, pgp2faEnrolChallengeKey); ch != "" && key != "" {
			if sealed, e := sealPGPChallenge(key, ch); e == nil {
				data.Sealed = sealed
			}
		}
		if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil {
			return
		}
		a.renderAs(w, "pgp2fa_enrol", http.StatusUnprocessableEntity, data)
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "account") {
		fail("challenge failed, please try again")
		return
	}
	// T-02: step-up re-authentication; a hijacked session must not enrol a factor.
	if u, uerr := a.auth.AuthUserByID(ctx, *uid); uerr != nil || u == nil {
		writeGenericError(w)
		return
	} else if okv, verr := VerifyPassword(r.FormValue("current_password"), u.PasswordHash); verr != nil || !okv {
		fail("current password is incorrect")
		return
	}
	ch := a.sm.GetString(ctx, pgp2faEnrolChallengeKey)
	issued, _ := strconv.ParseInt(a.sm.GetString(ctx, pgp2faEnrolIssuedKey), 10, 64)
	if ch == "" || !pgp2faChallengeFresh(issued, time.Now().Unix()) {
		fail("this challenge expired; load the page again for a fresh one")
		return
	}
	if !verifyPGPResponse(ch, r.FormValue("pgp_response")) {
		fail("that is not the decrypted challenge; decrypt the block with your private key and paste the whole line")
		return
	}
	if _, err := pg.pool.Exec(ctx, `UPDATE users SET pgp_2fa_enabled=true, updated_at=now() WHERE id=$1`, *uid); err != nil {
		log.Printf("server: pgp 2fa enrol write failed: %v", sanitizedErr(err))
		fail("could not enable the second factor")
		return
	}
	// F-14 (part 1): issue single-use backup codes at enrolment so PGP-key loss
	// does not lock the user out. Only generated when none exist yet; the raw
	// codes are shown exactly once (session), the SHA-256 hashes are stored.
	var existing string
	if err := pg.pool.QueryRow(ctx, `SELECT COALESCE(backup_codes,'') FROM users WHERE id=$1`, *uid).Scan(&existing); err == nil && existing == "" {
		if codes, gerr := generateBackupCodes(8); gerr == nil {
			hashed := strings.Join(hashBackupCodes(codes), ",")
			if _, werr := pg.pool.Exec(ctx, `UPDATE users SET backup_codes=$2, updated_at=now() WHERE id=$1 AND COALESCE(backup_codes,'')=''`, *uid, hashed); werr == nil {
				a.sm.Put(ctx, "backup_codes_show", codes) // rendered once on /account, then cleared
			} else {
				log.Printf("server: backup code store write failed: %v", sanitizedErr(werr))
			}
		} else {
			log.Printf("server: backup code generation failed: %v", sanitizedErr(gerr))
		}
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "pgp2fa.enrol", "users:"+uuidString(*uid), "{}")
	}
	a.sm.Remove(ctx, pgp2faEnrolChallengeKey)
	a.sm.Remove(ctx, pgp2faEnrolIssuedKey)
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

// generateBackupCodes returns n CSPRNG codes formatted XXXX-XXXX from a 32-char
// unambiguous alphabet (40 bits per character, 160 bits per code). Fail-closed:
// any CSPRNG error aborts generation entirely.
func generateBackupCodes(n int) ([]string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	max := big.NewInt(int64(len(alphabet)))
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		c := make([]byte, 0, 9)
		for j := 0; j < 8; j++ {
			if j == 4 {
				c = append(c, '-')
			}
			v, err := rand.Int(rand.Reader, max)
			if err != nil {
				return nil, err
			}
			c = append(c, alphabet[v.Int64()])
		}
		out = append(out, string(c))
	}
	return out, nil
}

// handleBackupCodesRegenerate replaces the backup-code set after step-up password + friction.
// Raw codes are shown exactly once via the session; only hashes are stored (T-01).
func (a *App) handleBackupCodesRegenerate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "account") {
		http.Redirect(w, r, "/account", http.StatusSeeOther)
		return
	}
	u, err := a.auth.AuthUserByID(ctx, *uid)
	if err != nil || u == nil {
		writeGenericError(w)
		return
	}
	if !u.PGP2FAEnabled {
		http.Error(w, "recovery codes belong to an enrolled PGP second factor", http.StatusConflict)
		return
	}
	if okv, verr := VerifyPassword(r.FormValue("current_password"), u.PasswordHash); verr != nil || !okv {
		http.Error(w, "current password is incorrect", http.StatusUnauthorized)
		return
	}
	codes, gerr := generateBackupCodes(8)
	if gerr != nil {
		writeGenericError(w)
		return
	}
	pg, okp := a.auth.(*PGAuthStore)
	if !okp {
		writeGenericError(w)
		return
	}
	if _, werr := pg.pool.Exec(ctx, `UPDATE users SET backup_codes=$2, updated_at=now() WHERE id=$1`, *uid, strings.Join(hashBackupCodes(codes), ",")); werr != nil {
		alertf("high", "ops", "backup code regenerate write failed: %v", sanitizedErr(werr))
		writeGenericError(w)
		return
	}
	a.sm.Put(ctx, "backup_codes_show", codes)
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "backup_codes.regenerate", "users:"+uuidString(*uid), "{}")
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
