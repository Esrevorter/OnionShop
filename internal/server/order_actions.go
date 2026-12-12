package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// escrowGraceDays is the buyer-inspection buffer added to a shipping option's
// eta_days to compute the auto-release deadline.
const escrowGraceDays = 3

// escrowExtendDays is the buyer's one-time inspection extension.
const escrowExtendDays = 7

// extendDeadline grants seven MORE days, not a fresh seven-day window. The
// original code set now+7, which SHORTENED the deadline whenever the remaining
// window exceeded a week (a day-1 extension on a 33-day window released the
// vendor's money 25 days early). The now+7 floor covers an overdue order whose
// deadline has passed but whose cron tick has not run yet: adding to a stale
// deadline could still land in the past and buy the buyer nothing.
func extendDeadline(now, current time.Time) time.Time {
	floor := now.UTC().AddDate(0, 0, escrowExtendDays)
	if current.IsZero() {
		return floor
	}
	if next := current.UTC().AddDate(0, 0, escrowExtendDays); next.After(floor) {
		return next
	}
	return floor
}

// extendOrderDeadline applies the extension once. The SQL guard refuses a
// second extension AND any write that would move the deadline backwards, so a
// shortening can never reach the row even if the caller computes it wrongly.
func extendOrderDeadline(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, now time.Time) (time.Time, bool, error) {
	var current pgtype.Timestamptz
	if err := pool.QueryRow(ctx, `SELECT auto_release_at FROM orders WHERE id=$1`, orderID).Scan(&current); err != nil {
		return time.Time{}, false, err
	}
	next := extendDeadline(now, current.Time)
	tag, err := pool.Exec(ctx, `
		UPDATE orders SET extended=true, auto_release_at=$1, updated_at=now()
		WHERE id=$2 AND status='shipped' AND extended=false
		  AND (auto_release_at IS NULL OR $1 > auto_release_at)`, next, orderID)
	if err != nil {
		return time.Time{}, false, err
	}
	if tag.RowsAffected() != 1 {
		return time.Time{}, false, nil
	}
	return next, true, nil
}

// autoReleaseDeadline is the single source of the buyer-inspection window:
// the shipping option's eta_days (fallback 14, clamped 1..60) PLUS the grace.
// A 30-day eta therefore yields 33 days — the original schema comment's
// "shipped_at + 14d" described only the fallback eta and omitted the grace.
func autoReleaseDeadline(now time.Time, etaDays int) time.Time {
	if etaDays < 1 || etaDays > 60 {
		etaDays = 14
	}
	return now.UTC().AddDate(0, 0, etaDays+escrowGraceDays)
}

func (a *App) registerOrderActionRoutes(r chi.Router) {
	buyer := a.RequireRole("customer", "vendor")
	vendor := a.RequireRole("vendor", "admin")
	r.Method(http.MethodPost, "/orders/{id}/ship", vendor(http.HandlerFunc(a.handleOrderShip)))
	r.Method(http.MethodPost, "/orders/{id}/cancel", buyer(http.HandlerFunc(a.handleOrderCancel)))
	r.Method(http.MethodPost, "/orders/{id}/extend", buyer(http.HandlerFunc(a.handleOrderExtend)))
	r.Method(http.MethodPost, "/orders/{id}/release", buyer(http.HandlerFunc(a.handleOrderRelease)))
}

func (a *App) handleOrderShip(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)

	var vid pgtype.UUID
	var status string
	if err := pool.QueryRow(r.Context(), `SELECT v.user_id, o.status FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`, id).Scan(&vid, &status); err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(vid) != uuidString(u) && CurrentRole(r.Context(), a.sm) != "admin" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "in_escrow" {
		http.Error(w, "order not in escrow", http.StatusBadRequest)
		return
	}

	// Numeric timing from the order's selected shipping option (fallback 14d).
	var etaDays int
	_ = pool.QueryRow(r.Context(), `
		SELECT COALESCE(so.eta_days, 14)
		FROM orders o LEFT JOIN shipping_options so ON so.id = o.shipping_option_id
		WHERE o.id=$1`, id).Scan(&etaDays)
	autoRelease := autoReleaseDeadline(time.Now(), etaDays)

	if _, err := pool.Exec(r.Context(), `
		UPDATE orders SET status='shipped', shipped_at=now(), auto_release_at=$1, updated_at=now()
		WHERE id=$2 AND status='in_escrow'`, autoRelease, id); err != nil {
		writeGenericError(w)
		return
	}

	note := r.FormValue("shipping_note")
	_ = notifyOrderEvent(r.Context(), pool, id, "shipped", note)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderExtend(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)

	var cid pgtype.UUID
	var status string
	var extended bool
	if err := pool.QueryRow(r.Context(), `SELECT customer_id, status, extended FROM orders WHERE id=$1`, id).Scan(&cid, &status, &extended); err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(cid) != uuidString(u) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "shipped" || extended {
		http.Error(w, "cannot extend", http.StatusBadRequest)
		return
	}

	newRelease, ok, err := extendOrderDeadline(r.Context(), pool, id, time.Now())
	if err != nil {
		log.Printf("server: extend deadline failed for order %s: %v", uuidString(id), err)
		writeGenericError(w)
		return
	}
	if !ok {
		http.Error(w, "cannot extend", http.StatusBadRequest)
		return
	}
	msg := fmt.Sprintf("New deadline: %s", newRelease.Format("2006-01-02"))
	_ = notifyOrderEvent(r.Context(), pool, id, "extended", msg)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderRelease(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)

	var cid, vid pgtype.UUID
	var status string
	var pico int64
	if err := pool.QueryRow(r.Context(), `SELECT customer_id, vendor_id, status, xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&cid, &vid, &status, &pico); err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(cid) != uuidString(u) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "shipped" {
		http.Error(w, "order not shipped", http.StatusBadRequest)
		return
	}

	var disputeCount int
	if err := pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM disputes WHERE order_id=$1 AND resolution IS NULL`, id).Scan(&disputeCount); err != nil {
		alertf("high", "ops", "dispute-count lookup failed for order %s; refusing release: %v", uuidString(id), sanitizedErr(err))
		writeGenericError(w)
		return
	}
	if disputeCount > 0 {
		http.Error(w, "cannot release (open dispute)", http.StatusBadRequest)
		return
	}
	// Money effects must survive client disconnect: a buyer closing the tab must
	// not cancel the ledger post or the state flip after escrow was credited.
	moneyCtx, moneyCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer moneyCancel()

	// Money integrity: credit the vendor BEFORE flipping state. PostEscrowRelease
	// is idempotent (release:/vendor-credit: keys), so a later failure is safely
	// retryable; discarding its error left released orders with uncredited vendors.
	if err := PostEscrowRelease(moneyCtx, pool, vid, id, pico); err != nil {
		log.Printf("server: escrow release ledger post failed for order %s: %v", uuidString(id), err)
		writeGenericError(w)
		return
	}
	if _, err := pool.Exec(moneyCtx, `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1 AND status='shipped'`, id); err != nil {
		writeGenericError(w)
		return
	}
	msg := "Buyer confirmed receipt."
	_ = notifyOrderEvent(moneyCtx, pool, id, "released", msg)
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}

func (a *App) handleOrderCancel(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || honeypotTriggered(r) || !a.requireFriction(w, r, "order") {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u, _ := parseUUID(uid)
	var cid pgtype.UUID
	var status string
	if err := pool.QueryRow(r.Context(), `SELECT customer_id, status FROM orders WHERE id=$1`, id).Scan(&cid, &status); err != nil {
		http.NotFound(w, r)
		return
	}
	if uuidString(cid) != uuidString(u) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if status != "in_escrow" {
		http.Error(w, "cannot cancel", http.StatusBadRequest)
		return
	}
	// Refund FIRST: if the broadcast or ledger fails the order stays in escrow
	// and the buyer can retry, instead of showing "refunded" with no money moved.
	if err := refundOrder(r.Context(), pool, NewMoneroProvider(), id); err != nil {
		alertf("high", "ops", "refund broadcast but ledger post failed for order %s: %v", uuidString(id), err)
		log.Printf("server: cancel refund failed for order %s: %v", uuidString(id), err)
		writeGenericError(w)
		return
	}
	moneyCtx, moneyCancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer moneyCancel()
	if _, err := pool.Exec(moneyCtx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status='in_escrow'`, id); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/orders/"+uuidString(id), http.StatusSeeOther)
}
