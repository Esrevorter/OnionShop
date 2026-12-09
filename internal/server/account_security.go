package server

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (a *App) handlePasswordForm(w http.ResponseWriter, r *http.Request) {
	a.render(w, "account_password", http.StatusOK, a.baseData(r))
}

func (a *App) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	uid, ok := a.currentUUID(r)
	if !ok {
		writeGenericError(w)
		return
	}
	pool, okp := a.deps.Pool.(*pgxpool.Pool)
	if !okp {
		writeGenericError(w)
		return
	}
	_ = r.ParseForm()
	cur, nw, cf := r.FormValue("current_password"), r.FormValue("new_password"), r.FormValue("confirm_password")
	data := a.baseData(r)
	fail := func(msg string) {
		data.Error = msg
		a.render(w, "account_password", http.StatusUnprocessableEntity, data)
	}
	setFE := func(k, v string) {
		if data.Errors == nil {
			data.Errors = map[string]string{}
		}
		data.Errors[k] = v
	}
	if nw != cf {
		setFE("confirm_password", "New passwords do not match.")
		fail("Check the highlighted fields.")
		return
	}
	if err := ValidatePasswordStrength(nw); err != nil {
		setFE("new_password", "Use a passphrase of 10-128 characters.")
		fail("Check the highlighted fields.")
		return
	}
	var hash string
	if pool.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id=$1`, uid).Scan(&hash) != nil {
		writeGenericError(w)
		return
	}
	if okv, errv := VerifyPassword(cur, hash); errv != nil || !okv {
		setFE("current_password", "Current password is incorrect.")
		fail("Check the highlighted fields.")
		return
	}
	nh, _, err := HashPassword(nw)
	if err != nil {
		writeGenericError(w)
		return
	}
	if _, err := pool.Exec(r.Context(), `UPDATE users SET password_hash=$1, updated_at=now() WHERE id=$2`, nh, uid); err != nil {
		writeGenericError(w)
		return
	}
	if ierr := a.InvalidateUserSessions(r.Context(), uid.String()); ierr != nil {
		alertf("high", "ops", "session invalidation failed for %s: %v", uid.String(), sanitizedErr(ierr))
		writeGenericError(w)
		return
	}
	_ = a.sm.RenewToken(r.Context())
	data.Flash = "Password changed. Other sessions were signed out."
	a.render(w, "account_password", http.StatusOK, data)
}

func (a *App) handleDeleteForm(w http.ResponseWriter, r *http.Request) {
	a.render(w, "account_delete", http.StatusOK, a.baseData(r))
}

func (a *App) handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	uid, ok := a.currentUUID(r)
	if !ok {
		writeGenericError(w)
		return
	}
	pool, okp := a.deps.Pool.(*pgxpool.Pool)
	if !okp {
		writeGenericError(w)
		return
	}
	_ = r.ParseForm()
	data := a.baseData(r)
	if r.FormValue("confirm") != "DELETE" {
		data.Error = "Type DELETE to confirm."
		a.render(w, "account_delete", http.StatusUnprocessableEntity, data)
		return
	}
	var hash string
	if pool.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id=$1`, uid).Scan(&hash) != nil {
		writeGenericError(w)
		return
	}
	if okv, errv := VerifyPassword(r.FormValue("password"), hash); errv != nil || !okv {
		data.Error = "Password is incorrect."
		a.render(w, "account_delete", http.StatusUnprocessableEntity, data)
		return
	}
	if _, err := pool.Exec(r.Context(), `UPDATE users SET status='deleted', username='deleted_'||left(id::text,8)||'_'||left(replace(gen_random_uuid()::text,'-',''),4), updated_at=now() WHERE id=$1`, uid); err != nil {
		writeGenericError(w)
		return
	}
	if ierr := a.InvalidateUserSessions(r.Context(), uid.String()); ierr != nil {
		alertf("high", "ops", "session invalidation failed for %s: %v", uid.String(), sanitizedErr(ierr))
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
