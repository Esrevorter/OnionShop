#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# ---- credentials ----
CRED_PATH = "CRED"
if not os.path.exists(CRED_PATH):
    print("❌ CRED file not found. Create it with:")
    print("  echo 'YOUR_USERNAME' > CRED")
    print("  echo 'YOUR_PAT' >> CRED")
    print("  echo 'CRED' >> .gitignore")
    sys.exit(1)

with open(CRED_PATH) as f:
    lines = [l.strip() for l in f.readlines() if l.strip()]
if len(lines) < 2:
    print("❌ CRED must have username on line 1, PAT on line 2")
    sys.exit(1)
USERNAME, PAT = lines[0], lines[1]
BASIC = base64.b64encode(f"{USERNAME}:{PAT}".encode()).decode()
GIT_AUTH = ["-c", f"http.extraHeader=Authorization: Basic {BASIC}"]

def git_push(msg):
    print("📦 Commit + push...")
    run(["git", "add", "internal/server/", "web/templates/", "internal/server/router.go"])
    diff = run(["git", "diff", "--cached", "--quiet"])
    if diff.returncode != 0:
        subprocess.run(["git", "commit", "-m", msg], check=True)
        result = subprocess.run(["git"] + GIT_AUTH + ["push"])
        if result.returncode != 0:
            print("❌ push failed"); sys.exit(1)
        print("  ✅ pushed")

def gates_and_deploy():
    print("🧪 Gates...")
    for cmd in (["go", "build", "./..."], ["go", "vet", "./internal/server"],
                ["go", "test", "./internal/server/...", "-count=1"]):
        g = run(cmd)
        if g.returncode != 0:
            print("❌ " + " ".join(cmd)); print((g.stdout or "") + (g.stderr or "")); sys.exit(1)
    d = run(["docker", "compose", "build", "app"])
    if d.returncode != 0:
        print("❌ docker"); print((d.stdout or "") + (d.stderr or "")); sys.exit(1)
    subprocess.run(["docker", "compose", "up", "-d", "--force-recreate", "app"], check=True)

# ==================================================================
# Feature 3: Dispute resolution
# ==================================================================
print("\n=== Feature 3: Dispute resolution ===")
open("internal/server/admin_dispute_handlers.go", "w").write(r'''package server

import (
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminDisputeRoutes(r chi.Router) {
	staff := a.RequireRole("mod", "admin")
	r.With(staff).Get("/admin/disputes", a.handleAdminDisputes)
	r.With(staff).Get("/admin/disputes/{id}", a.handleAdminDisputeDetail)
	r.With(staff).Post("/admin/disputes/{id}/release", a.handleAdminDisputeRelease)
	r.With(staff).Post("/admin/disputes/{id}/refund", a.handleAdminDisputeRefund)
}

type DisputeRow struct {
	IDStr     string
	OrderID   string
	OpenedBy  string
	Reason    string
	Status    string
	CreatedAt string
}

func (a *App) handleAdminDisputes(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Disputes []DisputeRow
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `
		SELECT d.id, d.order_id, u.username, d.reason,
		       CASE WHEN d.resolution IS NULL THEN 'open' ELSE d.resolution END,
		       d.created_at
		FROM disputes d JOIN users u ON u.id = d.opened_by
		ORDER BY d.created_at DESC`)
	if err != nil {
		log.Printf("server: admin disputes list failed: %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var d DisputeRow
			var id, oid interface{}
			var created interface{}
			if err := rows.Scan(&id, &oid, &d.OpenedBy, &d.Reason, &d.Status, &created); err != nil {
				continue
			}
			d.IDStr = formatUUID(id)
			d.OrderID = formatUUID(oid)
			d.CreatedAt = formatTime(created)
			data.Disputes = append(data.Disputes, d)
		}
	}
	a.renderAs(w, "admin_disputes", http.StatusOK, data)
}

func (a *App) handleAdminDisputeDetail(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.NotFound(w, r)
		return
	}
	data := struct {
		AuthData
		Dispute     DisputeRow
		Messages    []DisputeMessage
		OrderStatus string
	}{AuthData: a.baseData(r)}
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		return
	}
	var did, oid, ob interface{}
	var created interface{}
	err := pool.QueryRow(r.Context(), `
		SELECT d.id, d.order_id, u.username, d.reason,
		       CASE WHEN d.resolution IS NULL THEN 'open' ELSE d.resolution END,
		       d.created_at
		FROM disputes d JOIN users u ON u.id = d.opened_by
		WHERE d.id=$1`, id).
		Scan(&did, &oid, &data.Dispute.OpenedBy, &data.Dispute.Reason, &data.Dispute.Status, &created)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data.Dispute.IDStr = formatUUID(did)
	data.Dispute.OrderID = formatUUID(oid)
	data.Dispute.CreatedAt = formatTime(created)
	rows, err := pool.Query(r.Context(), `
		SELECT u.username, m.body, m.created_at
		FROM dispute_messages m JOIN users u ON u.id = m.author_id
		WHERE m.dispute_id=$1 ORDER BY m.created_at`, id)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var m DisputeMessage
			var created interface{}
			if err := rows.Scan(&m.Author, &m.Body, &created); err == nil {
				m.CreatedAt = formatTime(created)
				data.Messages = append(data.Messages, m)
			}
		}
	}
	_ = pool.QueryRow(r.Context(), `SELECT status FROM orders WHERE id=$1`, oid).Scan(&data.OrderStatus)
	a.renderAs(w, "admin_dispute_detail", http.StatusOK, data)
}

type DisputeMessage struct {
	Author    string
	Body      string
	CreatedAt string
}

func (a *App) handleAdminDisputeRelease(w http.ResponseWriter, r *http.Request) {
	a.adminDisputeResolve(w, r, EventDisputeResolvedRelease, "released")
}

func (a *App) handleAdminDisputeRefund(w http.ResponseWriter, r *http.Request) {
	a.adminDisputeResolve(w, r, EventDisputeResolvedRefund, "refunded")
}

func (a *App) adminDisputeResolve(w http.ResponseWriter, r *http.Request, event EscrowEvent, resolution string) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/disputes", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		http.Redirect(w, r, "/admin/disputes", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if len(reason) < 5 || len(reason) > 4000 {
		http.Error(w, "reason required (5-4000 chars)", http.StatusBadRequest)
		return
	}
	tx, err := pool.Begin(r.Context())
	if err != nil {
		writeGenericError(w)
		return
	}
	defer tx.Rollback(r.Context())
	var orderID interface{}
	var currentOrder string
	err = tx.QueryRow(r.Context(), `
		SELECT d.order_id, o.status
		FROM disputes d JOIN orders o ON o.id = d.order_id
		WHERE d.id=$1`, id).Scan(&orderID, &currentOrder)
	if err != nil {
		writeGenericError(w)
		return
	}
	next, err := Apply(EscrowState(currentOrder), event)
	if err != nil {
		writeGenericError(w)
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE orders SET status=$1, updated_at=now() WHERE id=$2`, string(next), orderID); err != nil {
		writeGenericError(w)
		return
	}
	if _, err := tx.Exec(r.Context(), `
		UPDATE disputes SET resolution=$1, resolved_by=$2, resolved_at=now() WHERE id=$3`, resolution, uid, id); err != nil {
		writeGenericError(w)
		return
	}
	_, _ = tx.Exec(r.Context(), `
		INSERT INTO audit_log (actor_id, actor_kind, action, target, details)
		VALUES ($1,'user',$2,$3,$4)`, uid, "dispute.resolve."+resolution, "disputes:"+id.String(), reason)
	if err := tx.Commit(r.Context()); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/disputes", http.StatusSeeOther)
}
''')

rt = open("internal/server/router.go").read()
if "registerAdminDisputeRoutes" not in rt:
    anchor = "a.registerAdminTicketRoutes(r)"
    if anchor not in rt:
        print("❌ anchor"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerAdminDisputeRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)

open("web/templates/page_admin_disputes.html", "w").write('''{{template "layout" .}}
{{define "title"}}Admin · Disputes · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header"><h1>Disputes</h1><a href="/admin" class="btn-secondary">← Dashboard</a></div>
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Dispute</th><th>Order</th><th>Opened by</th><th>Status</th><th>Opened</th></tr></thead>
      <tbody>
      {{if .Disputes}}
        {{range .Disputes}}
        <tr>
          <td><a href="/admin/disputes/{{.IDStr}}">{{.IDStr}}</a></td>
          <td><code>{{.OrderID}}</code></td>
          <td>{{.OpenedBy}}</td>
          <td><span class="badge badge-success">{{.Status}}</span></td>
          <td>{{.CreatedAt}}</td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="5" class="text-muted" style="text-align:center;">No disputes.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')

open("web/templates/page_admin_dispute_detail.html", "w").write('''{{template "layout" .}}
{{define "title"}}Admin · Dispute · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header"><h1>Dispute {{.Dispute.IDStr}}</h1><a href="/admin/disputes" class="btn-secondary">← All Disputes</a></div>
  <p class="muted">Order: <code>{{.Dispute.OrderID}}</code> (status: {{.OrderStatus}}) · opened by {{.Dispute.OpenedBy}} · {{.Dispute.CreatedAt}}</p>
  <div class="auth-card" style="margin-bottom:1rem;">
    <h2>Original complaint</h2>
    <p style="white-space:pre-wrap;">{{.Dispute.Reason}}</p>
  </div>
  {{if .Messages}}
  <div class="auth-card" style="margin-bottom:1rem;">
    <h2>Discussion</h2>
    {{range .Messages}}
    <div style="margin:.6rem 0; padding:.6rem .8rem; border-radius:.6rem; background:var(--surface); border:1px solid var(--line);">
      <p class="eyebrow">{{.Author}} · {{.CreatedAt}}</p>
      <p style="margin:0; white-space:pre-wrap;">{{.Body}}</p>
    </div>
    {{end}}
  </div>
  {{end}}
  {{if eq .Dispute.Status "open"}}
  <div style="display:grid; grid-template-columns:1fr 1fr; gap:1rem;">
    <form method="post" action="/admin/disputes/{{.Dispute.IDStr}}/release" class="auth-card" autocomplete="off">
      {{template "friction" .}}
      <label for="r1">Release to vendor — reason (required)</label>
      <textarea id="r1" name="reason" rows="3" maxlength="4000" required></textarea>
      <div class="form-actions"><button type="submit">Release Funds</button></div>
    </form>
    <form method="post" action="/admin/disputes/{{.Dispute.IDStr}}/refund" class="auth-card" autocomplete="off">
      {{template "friction" .}}
      <label for="r2">Refund to customer — reason (required)</label>
      <textarea id="r2" name="reason" rows="3" maxlength="4000" required></textarea>
      <div class="form-actions"><button type="submit" class="btn-danger">Refund</button></div>
    </form>
  </div>
  {{else}}
  <p class="muted">Dispute resolved as <strong>{{.Dispute.Status}}</strong>.</p>
  {{end}}
</section>
{{end}}
''')

gates_and_deploy()
git_push("feat(admin): dispute resolution via escrow state machine (release/refund with audit reason)")

# ==================================================================
# Feature 4: Audit log viewer
# ==================================================================
print("\n=== Feature 4: Audit log viewer ===")
open("internal/server/admin_audit_handlers.go", "w").write(r'''package server

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminAuditRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/audit", a.handleAdminAudit)
}

type AuditRow struct {
	Actor     string
	ActorKind string
	Action    string
	Target    string
	Details   string
	CreatedAt string
}

func (a *App) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Entries []AuditRow
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `
		SELECT COALESCE(u.username,''), a.actor_kind, a.action, a.target, a.details::text, a.created_at
		FROM audit_log a LEFT JOIN users u ON u.id = a.actor_id
		ORDER BY a.created_at DESC LIMIT 500`)
	if err != nil {
		log.Printf("server: audit list failed: %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var e AuditRow
			var created interface{}
			if err := rows.Scan(&e.Actor, &e.ActorKind, &e.Action, &e.Target, &e.Details, &created); err == nil {
				e.CreatedAt = formatTime(created)
				data.Entries = append(data.Entries, e)
			}
		}
	}
	a.renderAs(w, "admin_audit", http.StatusOK, data)
}
''')

rt = open("internal/server/router.go").read()
if "registerAdminAuditRoutes" not in rt:
    anchor = "a.registerAdminDisputeRoutes(r)"
    if anchor not in rt:
        print("❌ anchor"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerAdminAuditRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)

open("web/templates/page_admin_audit.html", "w").write('''{{template "layout" .}}
{{define "title"}}Admin · Audit Log · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header"><h1>Audit Log</h1><a href="/admin" class="btn-secondary">← Dashboard</a></div>
  <p class="muted">Last 500 privileged actions. Entries are immutable.</p>
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>When</th><th>Actor</th><th>Action</th><th>Target</th><th>Details</th></tr></thead>
      <tbody>
      {{if .Entries}}
        {{range .Entries}}
        <tr>
          <td>{{.CreatedAt}}</td>
          <td>{{if .Actor}}{{.Actor}}{{else}}<span class="muted">system</span>{{end}} ({{.ActorKind}})</td>
          <td><code>{{.Action}}</code></td>
          <td><code>{{.Target}}</code></td>
          <td style="max-width:400px; overflow:hidden; text-overflow:ellipsis;">{{.Details}}</td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="5" class="text-muted" style="text-align:center;">No audit entries.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')

gates_and_deploy()
git_push("feat(admin): audit log viewer (last 500 immutable entries)")

# ==================================================================
# Feature 5: Order management
# ==================================================================
print("\n=== Feature 5: Order management ===")
open("internal/server/admin_order_handlers.go", "w").write(r'''package server

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminOrderRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/orders", a.handleAdminOrders)
	r.With(admin).Post("/admin/orders/{id}/cancel", a.handleAdminForceCancel)
}

type AdminOrderRow struct {
	IDStr     string
	Customer  string
	Vendor    string
	TotalUSD  int64
	Status    string
	CreatedAt string
}

func (a *App) handleAdminOrders(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Orders []AdminOrderRow
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `
		SELECT o.id, u.username, v.shop_name, o.total_usd_cents, o.status, o.created_at
		FROM orders o
		JOIN users u ON u.id = o.customer_id
		JOIN vendors v ON v.id = o.vendor_id
		ORDER BY o.created_at DESC LIMIT 500`)
	if err != nil {
		log.Printf("server: admin orders list failed: %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var o AdminOrderRow
			var id interface{}
			var created interface{}
			if err := rows.Scan(&id, &o.Customer, &o.Vendor, &o.TotalUSD, &o.Status, &created); err == nil {
				o.IDStr = formatUUID(id)
				o.CreatedAt = formatTime(created)
				data.Orders = append(data.Orders, o)
			}
		}
	}
	a.renderAs(w, "admin_orders", http.StatusOK, data)
}

func (a *App) handleAdminForceCancel(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var current string
	if err := pool.QueryRow(r.Context(), `SELECT status FROM orders WHERE id=$1`, id).Scan(&current); err != nil {
		http.NotFound(w, r)
		return
	}
	next, err := Apply(EscrowState(current), EventCancelRequested)
	if err != nil {
		log.Printf("server: force cancel illegal transition: %v", err)
		http.Error(w, "order cannot be cancelled from current state", http.StatusBadRequest)
		return
	}
	if _, err := pool.Exec(r.Context(), `UPDATE orders SET status=$1, cancelled_at=now(), updated_at=now() WHERE id=$2`, string(next), id); err != nil {
		writeGenericError(w)
		return
	}
	_, _ = pool.Exec(r.Context(), `
		INSERT INTO audit_log (actor_id, actor_kind, action, target, details)
		VALUES ($1,'user','order.force_cancel',$2,'admin-initiated cancellation')`, uid, "orders:"+id.String())
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}
''')

rt = open("internal/server/router.go").read()
if "registerAdminOrderRoutes" not in rt:
    anchor = "a.registerAdminAuditRoutes(r)"
    if anchor not in rt:
        print("❌ anchor"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerAdminOrderRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)

open("web/templates/page_admin_orders.html", "w").write('''{{template "layout" .}}
{{define "title"}}Admin · Orders · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header"><h1>All Orders</h1><a href="/admin" class="btn-secondary">← Dashboard</a></div>
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Order</th><th>Customer</th><th>Vendor</th><th>Total</th><th>Status</th><th>Date</th><th>Actions</th></tr></thead>
      <tbody>
      {{if .Orders}}
        {{range .Orders}}
        <tr>
          <td><code>{{.IDStr}}</code></td>
          <td>{{.Customer}}</td>
          <td>{{.Vendor}}</td>
          <td>{{fmtFiat .TotalUSD $.PreferredCurrency}}</td>
          <td><span class="badge badge-success">{{.Status}}</span></td>
          <td>{{.CreatedAt}}</td>
          <td>
            {{if or (eq .Status "awaiting_payment") (eq .Status "in_escrow")}}
            <form method="post" action="/admin/orders/{{.IDStr}}/cancel" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <button type="submit" class="btn-danger btn-sm">Force Cancel</button>
            </form>
            {{else}}
            <span class="muted">terminal</span>
            {{end}}
          </td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="7" class="text-muted" style="text-align:center;">No orders.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')

gates_and_deploy()
git_push("feat(admin): all-orders list + force cancel via escrow state machine")

# ==================================================================
# Feature 6: Session management
# ==================================================================
print("\n=== Feature 6: Session management ===")
open("internal/server/admin_session_handlers.go", "w").write(r'''package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminSessionRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/users/{id}/sessions", a.handleAdminUserSessions)
	r.With(admin).Post("/admin/users/{id}/sessions/kill", a.handleAdminKillSessions)
}

type AdminSessionRow struct {
	ID        string
	ExpiresAt string
	CreatedAt string
	UpdatedAt string
}

func (a *App) handleAdminUserSessions(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.NotFound(w, r)
		return
	}
	data := struct {
		AuthData
		UserID   string
		Username string
		Sessions []AdminSessionRow
	}{AuthData: a.baseData(r)}
	data.UserID = id.String()
	_ = pool.QueryRow(r.Context(), `SELECT username FROM users WHERE id=$1`, id).Scan(&data.Username)
	rows, err := pool.Query(r.Context(), `
		SELECT id, expires_at, created_at, updated_at
		FROM sessions WHERE user_id=$1 ORDER BY updated_at DESC`, id)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var s AdminSessionRow
			var exp, created, updated interface{}
			if err := rows.Scan(&s.ID, &exp, &created, &updated); err == nil {
				s.ExpiresAt = formatTime(exp)
				s.CreatedAt = formatTime(created)
				s.UpdatedAt = formatTime(updated)
				data.Sessions = append(data.Sessions, s)
			}
		}
	}
	a.renderAs(w, "admin_user_sessions", http.StatusOK, data)
}

func (a *App) handleAdminKillSessions(w http.ResponseWriter, r *http.Request) {
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
		return
	}
	if err := a.InvalidateUserSessions(r.Context(), id.String()); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}
''')

rt = open("internal/server/router.go").read()
if "registerAdminSessionRoutes" not in rt:
    anchor = "a.registerAdminOrderRoutes(r)"
    if anchor not in rt:
        print("❌ anchor"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerAdminSessionRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)

tpl = open("web/templates/page_admin_users.html").read()
if "Sessions" not in tpl:
    tpl = tpl.replace(
        '<form method="post" action="/admin/users/{{.ID}}/role"',
        '<a href="/admin/users/{{.ID}}/sessions" class="btn-secondary btn-sm">Sessions</a>\n            <form method="post" action="/admin/users/{{.ID}}/role"')
    open("web/templates/page_admin_users.html", "w").write(tpl)

open("web/templates/page_admin_user_sessions.html", "w").write('''{{template "layout" .}}
{{define "title"}}Admin · Sessions · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Sessions for {{.Username}}</h1>
    <a href="/admin/users" class="btn-secondary">← Users</a>
  </div>
  <form method="post" action="/admin/users/{{.UserID}}/sessions/kill" style="margin-bottom:1rem;">
    <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
    <button type="submit" class="btn-danger">Kill All Sessions</button>
  </form>
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Session ID</th><th>Expires</th><th>Created</th><th>Last Active</th></tr></thead>
      <tbody>
      {{if .Sessions}}
        {{range .Sessions}}
        <tr>
          <td><code>{{.ID}}</code></td>
          <td>{{.ExpiresAt}}</td>
          <td>{{.CreatedAt}}</td>
          <td>{{.UpdatedAt}}</td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="4" class="text-muted" style="text-align:center;">No active sessions.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')

gates_and_deploy()
git_push("feat(admin): per-user session listing + kill all sessions")

print("\n✅ All 6 features deployed successfully!")
