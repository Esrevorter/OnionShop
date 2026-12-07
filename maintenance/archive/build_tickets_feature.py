#!/usr/bin/env python3
import subprocess, sys

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# ---------------------------------------------------------------- store
open("internal/server/ticket_store.go","w").write(r'''package server

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type TicketRow struct {
	IDStr     string
	Subject   string
	Category  string
	Status    string
	UpdatedAt string
}

type TicketMessageRow struct {
	Author    string
	Body      string
	CreatedAt string
	IsStaff   bool
}

func CreateTicket(ctx context.Context, pool *pgxpool.Pool, userID pgtype.UUID, category, subject, body string) (pgtype.UUID, error) {
	var id pgtype.UUID
	tx, err := pool.Begin(ctx)
	if err != nil {
		return id, fmt.Errorf("server: begin ticket tx: %w", err)
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (user_id, category, subject, status, priority)
		VALUES ($1,$2,$3,'open','normal') RETURNING id`, userID, category, subject).Scan(&id)
	if err != nil {
		return id, fmt.Errorf("server: insert ticket: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ticket_messages (ticket_id, author_id, body, is_staff)
		VALUES ($1,$2,$3,false)`, id, userID, body); err != nil {
		return id, fmt.Errorf("server: insert first ticket message: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return id, fmt.Errorf("server: commit ticket: %w", err)
	}
	return id, nil
}

func ListUserTickets(ctx context.Context, pool *pgxpool.Pool, userID pgtype.UUID) ([]TicketRow, error) {
	rows, err := pool.Query(ctx, `
		SELECT id, subject, category, status, updated_at
		FROM tickets WHERE user_id=$1 ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("server: list tickets: %w", err)
	}
	defer rows.Close()
	var out []TicketRow
	for rows.Next() {
		var t TicketRow
		var id pgtype.UUID
		var updated time.Time
		if err := rows.Scan(&id, &t.Subject, &t.Category, &t.Status, &updated); err != nil {
			return nil, fmt.Errorf("server: scan ticket: %w", err)
		}
		t.IDStr = uuidString(id)
		t.UpdatedAt = updated.Format("2006-01-02 15:04")
		out = append(out, t)
	}
	return out, rows.Err()
}

func GetUserTicket(ctx context.Context, pool *pgxpool.Pool, id, userID pgtype.UUID) (*TicketRow, error) {
	var t TicketRow
	var tid pgtype.UUID
	var updated time.Time
	err := pool.QueryRow(ctx, `
		SELECT id, subject, category, status, updated_at
		FROM tickets WHERE id=$1 AND user_id=$2`, id, userID).
		Scan(&tid, &t.Subject, &t.Category, &t.Status, &updated)
	if err != nil {
		return nil, err
	}
	t.IDStr = uuidString(tid)
	t.UpdatedAt = updated.Format("2006-01-02 15:04")
	return &t, nil
}

func ListTicketMessages(ctx context.Context, pool *pgxpool.Pool, id pgtype.UUID) ([]TicketMessageRow, error) {
	rows, err := pool.Query(ctx, `
		SELECT u.username, m.body, m.created_at, m.is_staff
		FROM ticket_messages m JOIN users u ON u.id = m.author_id
		WHERE m.ticket_id=$1 ORDER BY m.created_at`, id)
	if err != nil {
		return nil, fmt.Errorf("server: list ticket messages: %w", err)
	}
	defer rows.Close()
	var out []TicketMessageRow
	for rows.Next() {
		var m TicketMessageRow
		var created time.Time
		if err := rows.Scan(&m.Author, &m.Body, &created, &m.IsStaff); err != nil {
			return nil, fmt.Errorf("server: scan ticket message: %w", err)
		}
		m.CreatedAt = created.Format("2006-01-02 15:04")
		out = append(out, m)
	}
	return out, rows.Err()
}

// UserTicketEvent appends a message and moves the status through the
// ApplyTicket state machine (tickets.go), keeping transitions authoritative.
func UserTicketEvent(ctx context.Context, pool *pgxpool.Pool, id, userID pgtype.UUID, body string, ev TicketEvent) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("server: begin ticket event tx: %w", err)
	}
	defer tx.Rollback(ctx)
	var current string
	if err := tx.QueryRow(ctx, `SELECT status FROM tickets WHERE id=$1 AND user_id=$2`, id, userID).Scan(&current); err != nil {
		return fmt.Errorf("server: load ticket status: %w", err)
	}
	next, err := ApplyTicket(TicketStatus(current), ev)
	if err != nil {
		return err
	}
	if body != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ticket_messages (ticket_id, author_id, body, is_staff)
			VALUES ($1,$2,$3,false)`, id, userID, body); err != nil {
			return fmt.Errorf("server: insert ticket message: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE tickets SET status=$1, updated_at=now() WHERE id=$2`, string(next), id); err != nil {
		return fmt.Errorf("server: update ticket status: %w", err)
	}
	return tx.Commit(ctx)
}
''')
print("  ✅ ticket_store.go written")

# ---------------------------------------------------------------- handlers
open("internal/server/ticket_handlers.go","w").write(r'''package server

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ticketCategories = map[string]bool{
	"general": true, "order_problem": true, "vendor_report": true,
	"payment_issue": true, "bug_bounty": true, "account_recovery": true,
}

type TicketsData struct {
	AuthData
	Tickets []TicketRow
}

type TicketDetailData struct {
	AuthData
	Ticket   TicketRow
	Messages []TicketMessageRow
}

func (a *App) registerTicketRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodGet, "/tickets", anyUser(http.HandlerFunc(a.handleTicketsList)))
	r.Method(http.MethodGet, "/tickets/new", anyUser(http.HandlerFunc(a.handleTicketNew)))
	r.Method(http.MethodPost, "/tickets/new", anyUser(http.HandlerFunc(a.handleTicketCreate)))
	r.Method(http.MethodGet, "/tickets/{id}", anyUser(http.HandlerFunc(a.handleTicketDetail)))
	r.Method(http.MethodPost, "/tickets/{id}/reply", anyUser(http.HandlerFunc(a.handleTicketReply)))
	r.Method(http.MethodPost, "/tickets/{id}/close", anyUser(http.HandlerFunc(a.handleTicketClose)))
}

func (a *App) handleTicketsList(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	tickets, err := ListUserTickets(r.Context(), pool, uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	a.renderAs(w, "tickets", http.StatusOK, TicketsData{AuthData: a.baseData(r), Tickets: tickets})
}

func (a *App) handleTicketNew(w http.ResponseWriter, r *http.Request) {
	data := struct {
		AuthData
	}{AuthData: a.baseData(r)}
	if data.Captcha = a.newChallenge(w, r, "ticket"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "ticket_new", http.StatusOK, data)
}

func (a *App) handleTicketCreate(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "ticket") {
		http.Redirect(w, r, "/tickets/new", http.StatusSeeOther)
		return
	}
	category := strings.TrimSpace(r.FormValue("category"))
	subject := strings.TrimSpace(r.FormValue("subject"))
	body := strings.TrimSpace(r.FormValue("body"))
	if !ticketCategories[category] || len(subject) < 3 || len(subject) > 200 || len(body) < 1 || len(body) > 10000 {
		http.Redirect(w, r, "/tickets/new", http.StatusSeeOther)
		return
	}
	id, err := CreateTicket(r.Context(), pool, uid, category, subject, body)
	if err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/tickets/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleTicketDetail(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ticket, err := GetUserTicket(r.Context(), pool, id, uid)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	msgs, err := ListTicketMessages(r.Context(), pool, id)
	if err != nil {
		writeGenericError(w)
		return
	}
	a.renderAs(w, "ticket_detail", http.StatusOK, TicketDetailData{AuthData: a.baseData(r), Ticket: *ticket, Messages: msgs})
}

func (a *App) handleTicketReply(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "ticket") {
		http.Redirect(w, r, "/tickets/"+uuidString(id), http.StatusSeeOther)
		return
	}
	body := strings.TrimSpace(r.FormValue("body"))
	if len(body) < 1 || len(body) > 10000 {
		http.Redirect(w, r, "/tickets/"+uuidString(id), http.StatusSeeOther)
		return
	}
	if err := UserTicketEvent(r.Context(), pool, id, uid, body, TEventUserReplies); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/tickets/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleTicketClose(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "ticket") {
		http.Redirect(w, r, "/tickets/"+uuidString(id), http.StatusSeeOther)
		return
	}
	if err := UserTicketEvent(r.Context(), pool, id, uid, "", TEventUserCloses); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/tickets", http.StatusSeeOther)
}
''')
print("  ✅ ticket_handlers.go written")

# ---------------------------------------------------------------- templates
open("web/templates/page_tickets.html","w").write('''{{template "layout" .}}
{{define "title"}}Support Tickets · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Support Tickets</h1>
    <a href="/tickets/new" class="button">+ New Ticket</a>
  </div>
  <div class="table-container">
    <table class="data-table">
      <thead><tr><th>Ticket</th><th>Category</th><th>Status</th><th>Last Updated</th><th>Actions</th></tr></thead>
      <tbody>
      {{if .Tickets}}
        {{range .Tickets}}
        <tr>
          <td><a href="/tickets/{{.IDStr}}">{{.Subject}}</a></td>
          <td>{{.Category}}</td>
          <td><span class="badge {{if eq .Status "open"}}badge-success{{else if eq .Status "closed"}}badge-muted{{else}}badge-muted{{end}}">{{.Status}}</span></td>
          <td>{{.UpdatedAt}}</td>
          <td><a href="/tickets/{{.IDStr}}" class="btn-secondary">View</a></td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="5" class="text-muted" style="text-align:center; padding:2rem;">You have no support tickets.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')

open("web/templates/page_ticket_new.html","w").write('''{{template "layout" .}}
{{define "title"}}New Ticket · OnionShop{{end}}
{{define "body"}}
<section class="auth-layout">
  <div class="auth-intro">
    <p class="eyebrow">Support</p>
    <h1>Open a Support Ticket</h1>
  </div>
  <div class="auth-card" style="max-width:600px;">
    <form method="post" action="/tickets/new" autocomplete="off">
      {{template "friction" .}}
      <label for="category">Category</label>
      <select id="category" name="category" required>
        <option value="general">General question</option>
        <option value="order_problem">Order problem</option>
        <option value="vendor_report">Report a vendor</option>
        <option value="payment_issue">Payment issue</option>
        <option value="bug_bounty">Bug bounty</option>
        <option value="account_recovery">Account recovery</option>
      </select>
      <label for="subject">Subject (3-200 characters)</label>
      <input id="subject" type="text" name="subject" maxlength="200" required>
      <label for="body">Message (max 10000 characters)</label>
      <textarea id="body" name="body" rows="6" maxlength="10000" required></textarea>
      <div class="form-actions">
        <button type="submit">Submit Ticket</button>
        <a href="/tickets" class="btn-secondary">Cancel</a>
      </div>
    </form>
  </div>
</section>
{{end}}
''')

open("web/templates/page_ticket_detail.html","w").write('''{{template "layout" .}}
{{define "title"}}Ticket · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>{{.Ticket.Subject}}</h1>
    <a href="/tickets" class="btn-secondary">← All Tickets</a>
  </div>
  <p class="muted">{{.Ticket.Category}} · status: <strong>{{.Ticket.Status}}</strong> · updated {{.Ticket.UpdatedAt}}</p>
  <div class="auth-card" style="margin-bottom:1rem;">
    {{range .Messages}}
    <div style="margin:.6rem 0; padding:.6rem .8rem; border-radius:.6rem; background:var(--surface); border:1px solid var(--line);">
      <p class="eyebrow">{{.Author}}{{if .IsStaff}} · staff{{end}} · {{.CreatedAt}}</p>
      <p style="margin:0; white-space:pre-wrap;">{{.Body}}</p>
    </div>
    {{end}}
  </div>
  {{if ne .Ticket.Status "closed"}}
  <form method="post" action="/tickets/{{.Ticket.IDStr}}/reply" class="auth-card" autocomplete="off">
    {{template "friction" .}}
    <label for="body">Reply (max 10000 characters)</label>
    <textarea id="body" name="body" rows="4" maxlength="10000" required></textarea>
    <div class="form-actions"><button type="submit">Send Reply</button></div>
  </form>
  <form method="post" action="/tickets/{{.Ticket.IDStr}}/close" style="margin-top:.75rem;">
    <input type="hidden" name="csrf_token" value="{{.CsrfToken}}">
    <button type="submit" class="btn-danger btn-sm">Close Ticket</button>
  </form>
  {{else}}
  <p class="muted">This ticket is closed.</p>
  {{end}}
</section>
{{end}}
''')
print("  ✅ ticket templates written")

# ---------------------------------------------------------------- route registration (overrides placeholders)
rt = open("internal/server/router.go").read()
if "registerTicketRoutes" not in rt:
    anchor = "a.registerVendorStatsRoutes(r)"
    if anchor not in rt:
        print("❌ router anchor missing"); sys.exit(1)
    rt = rt.replace(anchor, anchor + "\n\ta.registerTicketRoutes(r)", 1)
    open("internal/server/router.go", "w").write(rt)
    print("  ✅ routes registered (override placeholder mounts)")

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
subprocess.run(["git","add","internal/server/","web/templates/"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    msg = ("feat(tickets): real support tickets (create/list/detail/reply/close). "
           "The old page used CSP-blocked onclick JS, a placeholder POST that discarded "
           "submissions, and a hardcoded empty list. Now: /tickets/new form with minted "
           "CAPTCHA, DB-backed list and detail pages, replies and closes routed through "
           "the existing ApplyTicket state machine.")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done. Hard-refresh /tickets and open a ticket end-to-end.")
