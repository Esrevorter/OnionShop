package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// U-107: a vendor payout that would take the rolling-window outflow past a
// configurable share of the hot wallet is HELD for explicit admin acknowledgement.
// Scope is vendor payouts only: refunds go to the buyer's checkout-verified address
// with amounts bounded by the order, and overpay/dust already has a kill switch,
// AutoCap and DailyCap in DecideOverpayRefund. This bounds a malicious or compromised
// VENDOR and runaway automation; it is NOT a defence against full app/DB compromise,
// where an attacker could rewrite refund_address or set velocity_acked_at directly.
// A capped hot balance with cold sweeps remains the only control that survives that.

// velocityHeld classifies with no I/O so the threshold is exhaustively testable.
// Comparison is in float64 deliberately: this is a threshold, not ledger arithmetic,
// and float avoids int64 overflow on spent+amount.
func velocityHeld(spent, amount, balance int64, pct float64) bool {
	if amount <= 0 {
		return false
	}
	if balance <= 0 {
		return true // nothing spendable: fail closed
	}
	return float64(spent+amount)*100 > float64(balance)*pct
}

// velocitySettings reads the admin-configurable threshold. An absent or malformed
// value falls back to the shipped default (10% / 1440 min) rather than disabling the
// gate, so a bad edit cannot silently open the drain.
func velocitySettings(ctx context.Context, pool *pgxpool.Pool) (float64, int) {
	pct, win := 10.0, 1440
	rows, err := pool.Query(ctx, `SELECT key, value FROM site_settings
		WHERE key IN ('withdraw_velocity_pct','withdraw_velocity_window_min')`)
	if err != nil {
		log.Printf("server: velocity settings read failed: %v", sanitizedErr(err))
		return pct, win
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) != nil {
			continue
		}
		switch k {
		case "withdraw_velocity_pct":
			if f, e := strconv.ParseFloat(strings.TrimSpace(v), 64); e == nil && f > 0 && f <= 100 {
				pct = f
			}
		case "withdraw_velocity_window_min":
			if n, e := strconv.Atoi(strings.TrimSpace(v)); e == nil && n > 0 && n <= 43200 {
				win = n
			}
		}
	}
	return pct, win
}

// velocityHoldCheck runs BEFORE the serialised paid-claim so a held payout never
// enters the claim/revert machinery. An unreadable balance HOLDS (unknown is not zero).
func (a *App) velocityHoldCheck(ctx context.Context, wid pgtype.UUID) bool {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		log.Printf("server: velocity hold for %s: pool is %T, not *pgxpool.Pool — holding", uuidString(wid), a.deps.Pool)
		return true
	}
	var acked bool
	if err := pool.QueryRow(ctx, `SELECT velocity_acked_at IS NOT NULL FROM withdrawals WHERE id=$1`, wid).Scan(&acked); err != nil {
		log.Printf("server: velocity ack read failed for %s: %v", uuidString(wid), sanitizedErr(err))
		return true
	}
	if acked {
		return false
	}
	ws, ok := a.vendor.(WithdrawalStore)
	if !ok {
		log.Printf("server: velocity hold for %s: vendor store %T does not implement WithdrawalStore — holding", uuidString(wid), a.vendor)
		return true
	}
	wr, err := ws.GetWithdrawal(ctx, wid)
	if err != nil || wr == nil {
		log.Printf("server: velocity hold for %s: withdrawal unreadable (%v) — holding", uuidString(wid), err)
		return true
	}
	pct, win := velocitySettings(ctx, pool)
	spent, serr := velocityWindowSpent(ctx, pool, win)
	if serr != nil {
		log.Printf("server: velocity window sum failed: %v", sanitizedErr(serr))
		return true
	}
	bal, berr := NewMoneroProvider().GetBalance(ctx)
	if berr != nil {
		a.velocitySetHold(ctx, pool, wid)
		alertOnce("high", "money", "withdraw-velocity-unverified:"+uuidString(wid),
			"payout %s HELD: hot-wallet balance unreadable (%v) — acknowledge after verifying funds", uuidString(wid), sanitizedErr(berr))
		return true
	}
	if !velocityHeld(spent, wr.AmountPiconero, bal, pct) {
		return false
	}
	a.velocitySetHold(ctx, pool, wid)
	alertOnce("high", "money", "withdraw-velocity-hold:"+uuidString(wid),
		"payout %s HELD: %d piconero takes the %d-min window to %d, over %.2f%% of hot-wallet %d — admin acknowledgement required",
		uuidString(wid), wr.AmountPiconero, win, spent+wr.AmountPiconero, pct, bal)
	return true
}

func (a *App) velocitySetHold(ctx context.Context, pool *pgxpool.Pool, wid pgtype.UUID) {
	if _, err := pool.Exec(ctx, `UPDATE withdrawals SET velocity_hold_at=COALESCE(velocity_hold_at, now()) WHERE id=$1`, wid); err != nil {
		log.Printf("server: velocity hold write failed for %s: %v", uuidString(wid), sanitizedErr(err))
	}
}

// handleAdminAckWithdrawalVelocity releases ONE held payout. It never sends: the
// operator still presses Pay now, which goes through the unchanged claim path.
func (a *App) handleAdminAckWithdrawalVelocity(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Error(w, "honeypot triggered", http.StatusUnprocessableEntity)
		return
	}
	uid := currentUserUUID(r.Context(), a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	wid, ok := parseUUID(chi.URLParam(r, "id"))
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	ct, err := pool.Exec(r.Context(), `UPDATE withdrawals SET velocity_acked_by=$2, velocity_acked_at=now()
		WHERE id=$1 AND velocity_hold_at IS NOT NULL AND velocity_acked_at IS NULL`, wid, *uid)
	if err != nil {
		log.Printf("server: velocity ack failed for %s: %v", uuidString(wid), sanitizedErr(err))
		writeGenericError(w)
		return
	}
	if ct.RowsAffected() == 0 {
		http.Error(w, "nothing to acknowledge", http.StatusConflict)
		return
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(r.Context(), *uid, "user", "withdrawal.velocity_ack",
			"withdrawal:"+uuidString(wid), fmt.Sprintf(`{"withdrawal":%q}`, uuidString(wid)))
	}
	http.Redirect(w, r, "/admin/withdrawals", http.StatusSeeOther)
}

func (a *App) handleAdminWithdrawalVelocitySettings(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Error(w, "honeypot triggered", http.StatusUnprocessableEntity)
		return
	}
	uid := currentUserUUID(r.Context(), a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("pct")), 64)
	if err != nil || f <= 0 || f > 100 {
		http.Error(w, "pct must be greater than 0 and at most 100", http.StatusBadRequest)
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("window_min")))
	if err != nil || n <= 0 || n > 43200 {
		http.Error(w, "window_min must be 1..43200", http.StatusBadRequest)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	for k, v := range map[string]string{
		"withdraw_velocity_pct":        strconv.FormatFloat(f, 'f', -1, 64),
		"withdraw_velocity_window_min": strconv.Itoa(n),
	} {
		if _, serr := pool.Exec(r.Context(), `INSERT INTO site_settings (key, value, updated_at) VALUES ($1,$2,now())
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, k, v); serr != nil {
			alertf("high", "ops", "velocity setting write failed: %v", sanitizedErr(serr))
			writeGenericError(w)
			return
		}
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(r.Context(), *uid, "user", "withdrawal.velocity_settings", "site:withdraw_velocity",
			fmt.Sprintf(`{"pct":%s,"window_min":%d}`, strconv.FormatFloat(f, 'f', -1, 64), n))
	}
	http.Redirect(w, r, "/admin/withdrawals", http.StatusSeeOther)
}

// velocityWindowSpent sums payouts CLAIMED PAID inside the window. It keys on
// reviewed_at, NOT updated_at: ReviewWithdrawal sets reviewed_at=now() but never
// touches updated_at, and withdrawals has no trigger maintaining it — so updated_at
// is creation time, and an old request paid today would fall outside the window,
// undercounting spend and making the gate too permissive. A paid row with NULL
// reviewed_at has an unknown payout time, so it COUNTS (fail closed).
func velocityWindowSpent(ctx context.Context, pool *pgxpool.Pool, windowMin int) (int64, error) {
	var spent int64
	err := pool.QueryRow(ctx, `SELECT COALESCE(SUM(amount_piconero),0) FROM withdrawals
		WHERE status='paid' AND (reviewed_at IS NULL OR reviewed_at > now() - make_interval(mins => $1::int))`, windowMin).Scan(&spent)
	return spent, err
}
