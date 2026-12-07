#!/usr/bin/env python3
import subprocess, sys

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# ---------------------------------------------------------------- handlers
open("internal/server/admin_user_admin.go","w").write(r'''package server

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

var adminUsernameRe = regexp.MustCompile(`^[a-z0-9_]{3,32}$`)

var adminAssignableRoles = map[string]bool{
	"customer": true, "vendor": true, "mod": true, "admin": true,
}

func (a *App) registerAdminUserAdminRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Post("/admin/users/create", a.handleAdminCreateUser)
	r.With(admin).Post("/admin/users/{id}/role", a.handleAdminSetRole)
}

func (a *App) adminUsersFail(w http.ResponseWriter, r *http.Request, msg string) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := adminUserListData{AuthData: a.baseData(r)}
	data.Error = msg
	if users, err := fetchAdminUsers(r.Context(), pool); err == nil {
		data.Users = users
	}
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "admin_users", http.StatusUnprocessableEntity, data)
}

func (a *App) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		a.adminUsersFail(w, r, "Human verification failed, please try again.")
		return
	}
	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	password := r.FormValue("password")
	role := strings.TrimSpace(r.FormValue("role"))
	shop := strings.TrimSpace(r.FormValue("shop_name"))
	if !adminUsernameRe.MatchString(username) {
		a.adminUsersFail(w, r, "Username must be 3-32 chars: lowercase letters, numbers, underscore.")
		return
	}
	if len(password) < 8 {
		a.adminUsersFail(w, r, "Initial password must be at least 8 characters.")
		return
	}
	if !adminAssignableRoles[role] {
		a.adminUsersFail(w, r, "Unknown role.")
		return
	}
	hash, _, err := HashPassword(password)
	if err != nil {
		writeGenericError(w)
		return
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (username, password_hash, role, status)
		VALUES ($1,$2,$3,'active')`, username, hash, role); err != nil {
		a.adminUsersFail(w, r, "Could not create user (username may already exist).")
		return
	}
	if role == "vendor" {
		if shop == "" {
			shop = username
		}
		_, _ = pool.Exec(ctx, `
			INSERT INTO vendors (user_id, shop_name, approved)
			SELECT id, $2, TRUE FROM users WHERE username = $1
			ON CONFLICT DO NOTHING`, username, shop)
	}
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (a *App) handleAdminSetRole(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		a.adminUsersFail(w, r, "Human verification failed, please try again.")
		return
	}
	uid := parseUUIDText(chi.URLParam(r, "id"))
	if !uid.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	role := strings.TrimSpace(r.FormValue("role"))
	if !adminAssignableRoles[role] {
		a.adminUsersFail(w, r, "Unknown role.")
		return
	}
	var targetRole string
	if err := pool.QueryRow(ctx, `SELECT role FROM users WHERE id=$1`, uid).Scan(&targetRole); err != nil {
		a.adminUsersFail(w, r, "User not found.")
		return
	}
	self := uuidString(uid) == CurrentUserID(ctx, a.sm)
	if self && role != "admin" {
		a.adminUsersFail(w, r, "You cannot remove your own admin role.")
		return
	}
	if targetRole == "admin" && role != "admin" {
		var adminCount int64
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE role='admin'`).Scan(&adminCount); err == nil {
			if adminCount <= 1 {
				a.adminUsersFail(w, r, "Refusing to demote the last remaining admin.")
				return
			}
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET role=$1, updated_at=now() WHERE id=$2`, role, uid); err != nil {
		writeGenericError(w)
		return
	}
	if err := a.InvalidateUserSessions(ctx, uuidString(uid)); err != nil {
		_ = err // non-fatal: sessions die at expiry anyway
	}
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}
''')
print("  ✅ admin_user_admin.go written")

# ---------------------------------------------------------------- mint admin captcha on users-page GET
ahp = "internal/server/admin_handlers.go"
ah = open(ahp).read()
old = """	data.Users = users
	a.renderAs(w, "admin_users", http.StatusOK, data)"""
new = """	data.Users = users
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "admin_users", http.StatusOK, data)"""
if old in ah and "newChallenge(w, r, \"admin\")" not in ah.split("func (a *App) handleAdminUsers")[1].split("func (a *App) handleAdminBanUser")[0]:
    ah = ah.replace(old, new, 1)
    open(ahp, "w").write(ah)
    print("  ✅ admin users GET now mints the CAPTCHA (first-submit works)")
else:
    print("  ℹ️  captcha mint already present or anchor changed")

# ---------------------------------------------------------------- routes
rt = open("internal/server/router.go").read()
if "registerAdminUserAdminRoutes" not in rt:
    anchor = "a.registerAdminRoutes(r)"
    if anchor not in rt:
        print("❌ router anchor missing"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerAdminUserAdminRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)
    print("  ✅ routes registered")

# ---------------------------------------------------------------- template rewrite
open("web/templates/page_admin_users.html","w").write('''{{template "layout" .}}
{{define "title"}}Admin · Users · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>User Administration</h1>
    <a href="/admin" class="btn-secondary">← Dashboard</a>
  </div>

  {{if .Error}}<div class="flash" role="alert" style="border-color:var(--danger,#f87171); color:#fca5a5;">{{.Error}}</div>{{end}}

  <div class="auth-card" style="max-width:520px; margin-bottom:2rem;">
    <h2>Create User</h2>
    <form method="post" action="/admin/users/create" autocomplete="off">
      {{template "friction" .}}
      <label for="username">Username (3-32, lowercase letters/numbers/underscore)</label>
      <input id="username" name="username" maxlength="32" required>
      <label for="password">Initial password (min 8 characters)</label>
      <input id="password" type="password" name="password" minlength="8" required>
      <label for="role">Role</label>
      <select id="role" name="role">
        <option value="customer">customer</option>
        <option value="vendor">vendor</option>
        <option value="mod">mod (operator)</option>
        <option value="admin">admin</option>
      </select>
      <label for="shop_name">Shop name (vendors only; defaults to username)</label>
      <input id="shop_name" name="shop_name" maxlength="60">
      <div class="form-actions"><button type="submit">Create User</button></div>
    </form>
    <p class="muted">Vendors are created pre-approved with their shop row. Share the initial password securely; the user should change it after first login.</p>
  </div>

  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Username</th><th>Role</th><th>Status</th><th>Joined</th><th>Actions</th></tr></thead>
      <tbody>
      {{range .Users}}
      <tr>
        <td><strong>{{.Username}}</strong></td>
        <td><span class="badge badge-success">{{.Role}}</span></td>
        <td><span class="badge {{if eq .Status "active"}}badge-success{{else}}badge-muted{{end}}">{{.Status}}</span></td>
        <td>{{.CreatedAt.Format "2006-01-02"}}</td>
        <td>
          <div style="display:flex; gap:.4rem; flex-wrap:wrap; align-items:center;">
            <form method="post" action="/admin/users/ban" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <input type="hidden" name="user_id" value="{{.ID}}">
              <input type="hidden" name="action" value="{{if eq .Status "banned"}}unban{{else}}ban{{end}}">
              <button type="submit" class="btn-danger btn-sm">{{if eq .Status "banned"}}Unban{{else}}Ban{{end}}</button>
            </form>
            <form method="post" action="/admin/users/{{.ID}}/reset-password" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <button type="submit" class="button secondary btn-sm">Reset PW</button>
            </form>
            <form method="post" action="/admin/users/{{.ID}}/role" style="display:inline-flex; gap:.3rem; align-items:center;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <select name="role" aria-label="New role for {{.Username}}">
                <option value="customer">customer</option>
                <option value="vendor">vendor</option>
                <option value="mod">mod</option>
                <option value="admin">admin</option>
              </select>
              <button type="submit" class="button secondary btn-sm">Set Role</button>
            </form>
          </div>
        </td>
      </tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')
print("  ✅ page_admin_users.html rewritten (create card + per-row role form)")

# ---------------------------------------------------------------- gates + deploy
print("🧪 Gates: build + vet + tests + docker...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
print("  ✅ gates pass")
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build failed"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ rebuilt + restarted")

print("📦 Commit + push...")
subprocess.run(["git","add","internal/server/","web/templates/page_admin_users.html"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    msg = ("feat(admin): create users with roles + change roles from the web UI. "
           "Admins can provision customers/vendors/mods/admins (vendors get an approved "
           "shop row in one step), change roles with self-demotion and last-admin guards, "
           "and the users page now mints its CAPTCHA on GET so forms work on first submit.")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done. /admin/users now has Create User + per-row Set Role.")
