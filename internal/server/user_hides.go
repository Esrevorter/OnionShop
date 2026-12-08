package server

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Clear actions are viewer-scoped hides. They reduce clutter and the user's
// on-site footprint without deleting ledger rows, counterparty copies, or
// moderation evidence. Terminal orders and resolved disputes only.

func (a *App) registerUserHideRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodPost, "/orders/clear-completed", anyUser(http.HandlerFunc(a.handleClearCompletedOrders)))
	r.Method(http.MethodPost, "/disputes/clear-resolved", anyUser(http.HandlerFunc(a.handleClearResolvedDisputes)))
}

func (a *App) handleClearCompletedOrders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	uid, ok2 := a.currentUUID(r)
	if !ok || !ok2 {
		writeGenericError(w)
		return
	}
	role := CurrentRole(ctx, a.sm)
	var n int64
	if role == "vendor" {
		var vid pgtype.UUID
		if err := pool.QueryRow(ctx, `SELECT id FROM vendors WHERE user_id=$1`, uid).Scan(&vid); err == nil {
			tag, _ := pool.Exec(ctx, `INSERT INTO order_hides (user_id, order_id)
				SELECT $1, id FROM orders WHERE vendor_id=$2 AND status IN ('released','refunded','cancelled')
				ON CONFLICT DO NOTHING`, uid, vid)
			n = tag.RowsAffected()
		}
	} else {
		tag, _ := pool.Exec(ctx, `INSERT INTO order_hides (user_id, order_id)
			SELECT $1, id FROM orders WHERE customer_id=$1 AND status IN ('released','refunded','cancelled')
			ON CONFLICT DO NOTHING`, uid)
		n = tag.RowsAffected()
	}
	_ = n
	http.Redirect(w, r, "/orders", http.StatusSeeOther)
}

func (a *App) handleClearResolvedDisputes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/disputes", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	uid, ok2 := a.currentUUID(r)
	if !ok || !ok2 {
		writeGenericError(w)
		return
	}
	if _, serr := pool.Exec(ctx, `INSERT INTO dispute_hides (user_id, dispute_id)
		SELECT $1, d.id FROM disputes d JOIN orders o ON o.id=d.order_id
		WHERE d.resolution IS NOT NULL AND (d.opened_by=$1 OR o.customer_id=$1 OR o.vendor_id IN (SELECT id FROM vendors WHERE user_id=$1))
		ON CONFLICT DO NOTHING`, uid); serr != nil {
		log.Printf("server: fail-soft write failed: %v", sanitizedErr(serr))
	}
	http.Redirect(w, r, "/disputes", http.StatusSeeOther)
}
