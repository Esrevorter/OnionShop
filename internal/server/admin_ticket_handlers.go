package server

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminTicketRoutes(r chi.Router) {
	staff := a.RequireRole("mod", "admin")
	r.With(staff).Get("/admin/tickets", a.handleAdminTickets)
	r.With(staff).Get("/admin/tickets/{id}", a.handleAdminTicketDetail)
	r.With(staff).Post("/admin/tickets/{id}/reply", a.handleAdminTicketReply)
	r.With(staff).Post("/admin/tickets/{id}/claim", a.handleAdminTicketClaim)
	r.With(staff).Post("/admin/tickets/{id}/resolve", a.handleAdminTicketResolve)
	r.With(staff).Post("/admin/tickets/{id}/close", a.handleAdminTicketClose)
}

func (a *App) handleAdminTickets(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Tickets []TicketRow
		Unread  int64
	}{AuthData: a.baseData(r)}
	if uid, oku := a.currentUUID(r); oku {
		data.Unread, _ = UnreadTicketsForStaff(r.Context(), pool, uid)
	}
	rows, err := pool.Query(r.Context(), `
		SELECT t.id, t.subject, t.category, t.status, t.updated_at
		FROM tickets t ORDER BY t.updated_at DESC LIMIT 200`)
	if err != nil {
		log.Printf("server: admin tickets list failed: %v", err)
		a.renderAs(w, "admin_tickets", http.StatusOK, data)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var t TicketRow
		var id interface{}
		var updated interface{}
		if err := rows.Scan(&id, &t.Subject, &t.Category, &t.Status, &updated); err != nil {
			continue
		}
		t.IDStr = formatUUID(id)
		t.UpdatedAt = formatTime(updated)
		data.Tickets = append(data.Tickets, t)
	}
	a.renderAs(w, "admin_tickets", http.StatusOK, data)
}

func (a *App) handleAdminTicketDetail(w http.ResponseWriter, r *http.Request) {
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
		Ticket   TicketRow
		Messages []TicketMessageRow
		Notice   string
	}{AuthData: a.baseData(r)}
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		return
	}
	var tid interface{}
	var updated interface{}
	err := pool.QueryRow(r.Context(), `
		SELECT id, subject, category, status, updated_at FROM tickets WHERE id=$1`, id).
		Scan(&tid, &data.Ticket.Subject, &data.Ticket.Category, &data.Ticket.Status, &updated)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data.Ticket.IDStr = formatUUID(tid)
	data.Notice = r.URL.Query().Get("notice")
	data.Ticket.UpdatedAt = formatTime(updated)
	if uid, oku := a.currentUUID(r); oku {
		MarkTicketRead(r.Context(), pool, id, uid)
	}
	msgs, err := ListTicketMessages(r.Context(), pool, id)
	if err == nil {
		data.Messages = msgs
	}
	a.renderAs(w, "admin_ticket_detail", http.StatusOK, data)
}

func (a *App) handleAdminTicketReply(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/tickets", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/tickets", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	body := strings.TrimSpace(r.FormValue("body"))
	if len(body) < 1 || len(body) > 10000 {
		http.Redirect(w, r, "/admin/tickets/"+id.String(), http.StatusSeeOther)
		return
	}
	if err := StaffTicketReply(r.Context(), pool, id, uid, body); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/tickets/"+id.String(), http.StatusSeeOther)
}

func (a *App) handleAdminTicketResolve(w http.ResponseWriter, r *http.Request) {
	a.adminTicketStaffEvent(w, r, TEventStaffResolves, "resolved")
}

func (a *App) handleAdminTicketClose(w http.ResponseWriter, r *http.Request) {
	a.adminTicketStaffEvent(w, r, TEventStaffCloses, "closed")
}

func (a *App) adminTicketStaffEvent(w http.ResponseWriter, r *http.Request, ev TicketEvent, action string) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/tickets", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "admin") {
		// U-24: never silently bounce a staff decision; say what failed.
		http.Error(w, "challenge failed - reload the ticket and submit again", http.StatusUnprocessableEntity)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if RequiresReason(ev) && (len(reason) < 5 || len(reason) > 4000) {
		http.Error(w, "reason required (5-4000 chars)", http.StatusBadRequest)
		return
	}
	tx, err := pool.Begin(r.Context())
	if err != nil {
		log.Printf("server: ticket %s begin failed: %v", ev, sanitizedErr(err))
		writeGenericError(w)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	var current string
	if err := tx.QueryRow(r.Context(), `SELECT status FROM tickets WHERE id=$1 FOR UPDATE`, id).Scan(&current); err != nil {
		http.NotFound(w, r)
		return
	}
	next, err := ApplyTicket(TicketStatus(current), ev)
	if err != nil {
		// U-37: guide the operator instead of a raw error page. Resolve requires a
		// staff reply first; Close is the legal move on an unanswered ticket.
		msg := "That move is not allowed from status " + current + "."
		if ev == TEventStaffResolves && current == "open" {
			msg = "Resolve unlocks after your first reply. To close an unanswered ticket, use Close Ticket."
		}
		http.Redirect(w, r, "/admin/tickets/"+id.String()+"?notice="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE tickets SET status=$1, updated_at=now() WHERE id=$2`, string(next), id); err != nil {
		log.Printf("server: ticket %s update failed: %v", ev, sanitizedErr(err))
		writeGenericError(w)
		return
	}
	if RequiresReason(ev) {
		// U-26: an audit failure must abort the action loudly, not poison the tx
		// into an opaque commit-rollback 500.
		det, derr := json.Marshal(map[string]string{"reason": reason})
		if derr != nil {
			writeGenericError(w)
			return
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO audit_log (actor_id, actor_kind, action, target, details)
			VALUES ($1,'user',$2,$3,$4)`, uid, "ticket."+string(ev), "tickets:"+id.String(), det); err != nil {
			log.Printf("server: ticket %s audit insert failed: %v", ev, sanitizedErr(err))
			writeGenericError(w)
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		log.Printf("server: ticket %s commit failed: %v", ev, sanitizedErr(err))
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/tickets/"+id.String(), http.StatusSeeOther)
}

func (a *App) handleAdminTicketClaim(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/tickets", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	won, err := ClaimTicket(r.Context(), pool, id, uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	if !won {
		http.Error(w, "ticket already claimed by another operator", http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/admin/tickets/"+id.String(), http.StatusSeeOther)
}
