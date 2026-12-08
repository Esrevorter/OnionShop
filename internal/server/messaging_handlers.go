package server

import (
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type MessagesData struct {
	AuthData
	Threads []ThreadRow
}

type ThreadData struct {
	AuthData
	ThreadID  string
	OtherName string
	HasOrder  bool
	Messages  []MessageRow
}

func (a *App) registerMessagingRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodGet, "/messages", anyUser(http.HandlerFunc(a.handleMessagesInbox)))
	r.Method(http.MethodPost, "/messages/clear", anyUser(http.HandlerFunc(a.handleClearInbox)))
	r.Method(http.MethodGet, "/messages/start", anyUser(http.HandlerFunc(a.handleMessageStart)))
	r.Method(http.MethodGet, "/messages/{id}", anyUser(http.HandlerFunc(a.handleMessageThread)))
	r.Method(http.MethodPost, "/messages/{id}/reply", anyUser(http.HandlerFunc(a.handleMessageReply)))
	r.Method(http.MethodPost, "/messages/{id}/hide", anyUser(http.HandlerFunc(a.handleThreadHide)))
	r.Method(http.MethodPost, "/messages/{id}/unhide", anyUser(http.HandlerFunc(a.handleThreadUnhide)))
	r.Method(http.MethodPost, "/messages/msg/{mid}/delete", anyUser(http.HandlerFunc(a.handleMessageDelete)))
}

func (a *App) msgPool() (*pgxpool.Pool, bool) {
	p, ok := a.deps.Pool.(*pgxpool.Pool)
	return p, ok
}

func (a *App) handleMessagesInbox(w http.ResponseWriter, r *http.Request) {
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
	threads, err := ListThreadsForUser(r.Context(), pool, uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	a.renderAs(w, "messages", http.StatusOK, MessagesData{AuthData: a.baseData(r), Threads: threads})
}

// handleMessageStart opens (or creates) the thread for an order and redirects
// into it. Participants are derived from the order so neither side can spoof.
func (a *App) handleMessageStart(w http.ResponseWriter, r *http.Request) {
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
	orderStr := strings.TrimSpace(r.URL.Query().Get("order"))
	orderID, ok := parseUUID(orderStr)
	if !ok {
		http.Redirect(w, r, "/messages", http.StatusSeeOther)
		return
	}
	var customer, vendorUser pgtype.UUID
	err := pool.QueryRow(r.Context(), `
		SELECT o.customer_id, v.user_id
		FROM orders o JOIN vendors v ON v.id = o.vendor_id
		WHERE o.id=$1 AND (o.customer_id=$2 OR v.user_id=$2)`, orderID, uid).Scan(&customer, &vendorUser)
	if err != nil {
		http.Redirect(w, r, "/messages", http.StatusSeeOther)
		return
	}
	other := vendorUser
	if uuidString(uid) == uuidString(vendorUser) {
		other = customer
	}
	tid, err := EnsureThread(r.Context(), pool, uid, other, orderID)
	if err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
}

func (a *App) handleMessageThread(w http.ResponseWriter, r *http.Request) {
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
	tid, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	mine, err := ThreadParticipant(r.Context(), pool, tid, uid)
	if err != nil || !mine {
		http.NotFound(w, r)
		return
	}
	msgs, err := ListThreadMessages(r.Context(), pool, tid, uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	MarkThreadRead(r.Context(), pool, tid, uid)
	var otherName string
	var hasOrder bool
	if serr := pool.QueryRow(r.Context(), `
		SELECT o.username, t.order_ref IS NOT NULL
		FROM threads t JOIN users o ON o.id = (CASE WHEN t.participant_a=$2 THEN t.participant_b ELSE t.participant_a END)
		WHERE t.id=$1`, tid, uid).Scan(&otherName, &hasOrder); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	a.renderAs(w, "message_thread", http.StatusOK, ThreadData{
		AuthData: a.baseData(r), ThreadID: uuidString(tid), OtherName: otherName, HasOrder: hasOrder, Messages: msgs,
	})
}

func (a *App) handleMessageReply(w http.ResponseWriter, r *http.Request) {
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
	tid, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	mine, err := ThreadParticipant(r.Context(), pool, tid, uid)
	if err != nil || !mine {
		http.NotFound(w, r)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
		return
	}
	body := strings.TrimSpace(r.FormValue("body"))
	if len(body) < 1 || len(body) > 5000 {
		http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
		return
	}
	if err := AppendMessage(r.Context(), pool, tid, uid, body); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
}

func (a *App) handleThreadHide(w http.ResponseWriter, r *http.Request) {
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
	tid, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if mine, err := ThreadParticipant(r.Context(), pool, tid, uid); err != nil || !mine {
		http.NotFound(w, r)
		return
	}
	_ = HideThread(r.Context(), pool, tid, uid)
	http.Redirect(w, r, "/messages", http.StatusSeeOther)
}
func (a *App) handleThreadUnhide(w http.ResponseWriter, r *http.Request) {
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
	tid, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if mine, err := ThreadParticipant(r.Context(), pool, tid, uid); err != nil || !mine {
		http.NotFound(w, r)
		return
	}
	_ = UnhideThread(r.Context(), pool, tid, uid)
	http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
}
func (a *App) handleMessageDelete(w http.ResponseWriter, r *http.Request) {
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
	mid, err := parseUUIDParam(r, "mid")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var tid pgtype.UUID
	if serr := pool.QueryRow(r.Context(), `SELECT thread_id FROM messages WHERE id=$1`, mid).Scan(&tid); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	_ = DeleteOwnMessage(r.Context(), pool, mid, uid)
	http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
}

func (a *App) handleClearInbox(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/messages", http.StatusSeeOther)
		return
	}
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
	rows, err := pool.Query(ctx, `SELECT id FROM threads WHERE participant_a=$1 OR participant_b=$1`, uid)
	if err != nil {
		writeGenericError(w)
		return
	}
	var ids []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if _, serr := pool.Exec(ctx, `INSERT INTO thread_hidden (user_id, thread_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, uid, id); serr != nil {
			log.Printf("server: fail-soft write failed: %v", sanitizedErr(serr))
		}
	}
	http.Redirect(w, r, "/messages", http.StatusSeeOther)
}
