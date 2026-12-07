#!/usr/bin/env python3
import subprocess, sys

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# handlers
open("internal/server/admin_vendor_queue.go","w").write(r'''package server

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PendingVendor struct {
	VendorID  string
	UserID    string
	ShopName  string
	Username  string
	CreatedAt string
}

func (a *App) registerAdminVendorQueueRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/vendors", a.handleAdminVendors)
	r.With(admin).Post("/admin/vendors/{id}/approve", a.handleAdminApproveVendor)
	r.With(admin).Post("/admin/vendors/{id}/reject", a.handleAdminRejectVendor)
}

func (a *App) handleAdminVendors(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Pending []PendingVendor
	}{AuthData: a.baseData(r)}
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		return
	}
	rows, err := pool.Query(r.Context(), `
		SELECT v.id, v.user_id, v.shop_name, u.username, v.created_at
		FROM vendors v JOIN users u ON u.id = v.user_id
		WHERE v.approved = FALSE ORDER BY v.created_at`)
	if err != nil {
		log.Printf("server: pending vendors query failed: %v", err)
		data.Error = "Could not load pending applications"
		a.renderAs(w, "admin_vendors", http.StatusOK, data)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var p PendingVendor
		var vid, uid interface{ Valid() bool }
		var created interface{}
		// use generic scan since we're joining two tables
		var vidRaw, uidRaw interface{}
		if err := rows.Scan(&vidRaw, &uidRaw, &p.ShopName, &p.Username, &created); err != nil {
			continue
		}
		// convert to strings via format
		p.VendorID = formatUUID(vidRaw)
		p.UserID = formatUUID(uidRaw)
		p.CreatedAt = formatTime(created)
		data.Pending = append(data.Pending, p)
	}
	a.renderAs(w, "admin_vendors", http.StatusOK, data)
}

func formatUUID(v interface{}) string {
	if v == nil {
		return ""
	}
	type stringer interface{ String() string }
	if s, ok := v.(stringer); ok {
		return s.String()
	}
	return ""
}

func formatTime(v interface{}) string {
	if v == nil {
		return ""
	}
	type stringer interface{ String() string }
	if s, ok := v.(stringer); ok {
		return s.String()
	}
	return ""
}

func (a *App) handleAdminApproveVendor(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		http.Redirect(w, r, "/admin/vendors", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	_, err := pool.Exec(r.Context(), `UPDATE vendors SET approved=TRUE WHERE id=$1`, id)
	if err != nil {
		log.Printf("server: approve vendor failed: %v", err)
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/vendors", http.StatusSeeOther)
}

func (a *App) handleAdminRejectVendor(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		http.Redirect(w, r, "/admin/vendors", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	_, err := pool.Exec(r.Context(), `DELETE FROM vendors WHERE id=$1`, id)
	if err != nil {
		log.Printf("server: reject vendor failed: %v", err)
	}
	http.Redirect(w, r, "/admin/vendors", http.StatusSeeOther)
}
''')
print("  ✅ admin_vendor_queue.go")

# routes
rt = open("internal/server/router.go").read()
if "registerAdminVendorQueueRoutes" not in rt:
    anchor = "a.registerAdminRoutes(r)"
    if anchor not in rt:
        print("❌ anchor"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerAdminVendorQueueRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)
    print("  ✅ routes registered")

# template
open("web/templates/page_admin_vendors.html","w").write('''{{template "layout" .}}
{{define "title"}}Admin · Vendor Queue · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Vendor Application Queue</h1>
    <a href="/admin" class="btn-secondary">← Dashboard</a>
  </div>
  {{if .Error}}<div class="flash" role="alert" style="border-color:var(--danger,#f87171);">{{.Error}}</div>{{end}}
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Shop</th><th>Applicant</th><th>Applied</th><th>Actions</th></tr></thead>
      <tbody>
      {{if .Pending}}
        {{range .Pending}}
        <tr>
          <td><strong>{{.ShopName}}</strong></td>
          <td>{{.Username}}</td>
          <td>{{.CreatedAt}}</td>
          <td style="display:flex; gap:.4rem;">
            <form method="post" action="/admin/vendors/{{.VendorID}}/approve" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <button type="submit" class="button btn-sm">Approve</button>
            </form>
            <form method="post" action="/admin/vendors/{{.VendorID}}/reject" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <button type="submit" class="btn-danger btn-sm">Reject</button>
            </form>
          </td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="4" class="text-muted" style="text-align:center; padding:2rem;">No pending applications.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')
print("  ✅ template written")

print("🧪 Gates...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
print("  ✅ gates pass")
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)

print("📦 Commit + push...")
subprocess.run(["git","add","internal/server/admin_vendor_queue.go","internal/server/router.go","web/templates/page_admin_vendors.html"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","feat(admin): vendor application queue (list/approve/reject)"], check=True)
    subprocess.run(["git","push"], check=True)
print("✅ Feature 1 done: /admin/vendors shows pending applications")
