package server

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// WithdrawalRecord represents a row from the withdrawals table.
type WithdrawalRecord struct {
	ID             pgtype.UUID
	VendorID       pgtype.UUID
	AmountPiconero int64
	XmrAddress     string
	Status         string
	CreatedAt      time.Time
}

// WithdrawalStore defines database operations for withdrawals and wallet balances.
type WithdrawalStore interface {
	VendorGetByUser(ctx context.Context, userID pgtype.UUID) (*VendorRecord, error)
	GetVendorBalanceSat(ctx context.Context, vendorID pgtype.UUID) (int64, error)
	CreateWithdrawalRequest(ctx context.Context, vendorID pgtype.UUID, amountPiconero int64, xmrAddress string) error
	ListWithdrawalsByVendor(ctx context.Context, vendorID pgtype.UUID) ([]WithdrawalRecord, error)
	ListPendingWithdrawals(ctx context.Context) ([]WithdrawalRecord, error)
	ReviewWithdrawal(ctx context.Context, withdrawalID pgtype.UUID, reviewerID pgtype.UUID, status string) error
	GetWithdrawal(ctx context.Context, withdrawalID pgtype.UUID) (*WithdrawalRecord, error)
}

// RegisterWithdrawalRoutes mounts wallet and withdrawal routes.
func (a *App) RegisterWithdrawalRoutes(r chi.Router, store WithdrawalStore) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	adminOnly := a.RequireRole("admin")

	r.Method(http.MethodPost, "/wallet/withdraw", anyUser(http.HandlerFunc(a.handleWithdrawSubmit)))
	r.Method(http.MethodGet, "/admin/withdrawals", adminOnly(http.HandlerFunc(a.handleAdminWithdrawals)))
	r.Method(http.MethodPost, "/admin/withdrawals/{id}/review", adminOnly(http.HandlerFunc(a.handleAdminReviewWithdrawal)))
	r.Method(http.MethodPost, "/admin/withdrawals/{id}/ack-velocity", adminOnly(http.HandlerFunc(a.handleAdminAckWithdrawalVelocity)))
	r.Method(http.MethodPost, "/admin/withdrawals/velocity-settings", adminOnly(http.HandlerFunc(a.handleAdminWithdrawalVelocitySettings)))
}

func (a *App) handleWithdrawSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	fail := func(msg string) { a.renderWalletPage(w, r, http.StatusUnprocessableEntity, msg, "") }
	if honeypotTriggered(r) || !a.requireFriction(w, r, "withdraw") {
		fail("Human verification failed, please try again.")
		return
	}
	if a.auth == nil {
		fail("service unavailable")
		return
	}
	v, err := a.auth.VendorGetByUser(ctx, *uid)
	if err != nil || v == nil || !v.Approved {
		fail("only approved vendors can request withdrawals")
		return
	}
	// The wallet form posts amount_xmr (decimal XMR). Reading amount_piconero
	// meant the value was always empty and every request failed validation.
	amountStr := strings.TrimSpace(r.FormValue("amount_xmr"))
	if amountStr == "" {
		amountStr = strings.TrimSpace(r.FormValue("amount_piconero"))
	}
	amountPiconero, err := parseDecimalUnits(amountStr, 12)
	if err != nil {
		fail("invalid withdrawal amount: " + err.Error())
		return
	}
	if amountPiconero <= 0 {
		fail("withdrawal amount must be greater than zero")
		return
	}
	// Money integrity: never accept a request beyond available balance
	// (ledger credits minus debits, less withdrawals still pending/approved).
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		var reserved int64
		// F-07: fail closed. If the reserved-withdrawals read errors, we cannot
		// prove the request fits within available balance — reject rather than
		// treating reserved as 0 and allowing an over-withdrawal.
		if rerr := pool.QueryRow(ctx, `SELECT COALESCE(SUM(amount_piconero),0) FROM withdrawals WHERE vendor_id=$1 AND status IN ('requested','approved')`, v.ID).Scan(&reserved); rerr != nil {
			log.Printf("ALERT withdrawal: reserved-balance query failed for vendor %s: %v", uuidString(v.ID), sanitizedErr(rerr))
			fail("service unavailable, please try again")
			return
		}
		if available := VendorBalancePiconero(ctx, pool, v.ID) - reserved; amountPiconero > available {
			fail("amount exceeds your available balance")
			return
		}
	}
	xmrAddress := strings.TrimSpace(r.FormValue("xmr_address"))
	if xmrAddress == "" {
		fail("monero address is required")
		return
	}
	// Validate against the RPC that must actually send, and refuse a foreign-network
	// address here rather than at payout. A mainnet address on a testnet stack
	// previously reached the admin as an opaque 502.
	if ok, net, verr := CheckXMRAddress(ctx, xmrAddress); verr != nil {
		fail("could not verify that address right now; please try again")
		return
	} else if !ok {
		fail("that does not look like a valid Monero address")
		return
	} else if want, nerr := DaemonNettype(ctx); nerr == nil && want != "" && net != "" && net != want {
		fail("that address is on " + net + "; this market runs on " + want)
		return
	}
	ws, ok := a.vendor.(WithdrawalStore)
	if !ok {
		fail("withdrawal service unavailable")
		return
	}
	if err := ws.CreateWithdrawalRequest(ctx, v.ID, amountPiconero, xmrAddress); err != nil {
		log.Printf("server: create withdrawal failed: %v", sanitizedErr(err))
		fail("could not create withdrawal request; please try again")
		return
	}
	a.renderWalletPage(w, r, http.StatusOK, "", "Withdrawal request submitted (subject to review).")
}

type AdminWithdrawalView struct {
	Held       bool
	Acked      bool
	IDStr      string
	VendorName string
	AmountPico int64
	XmrAddress string
	Status     string
	CreatedAt  string
}

type AdminWithdrawalsData struct {
	AuthData
	HeldCount         int64
	VelocityPct       string
	VelocityWindowMin string
	BudgetXMR         string
	Withdrawals       []AdminWithdrawalView
	Error             string
}

func (a *App) handleAdminWithdrawals(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	data := AdminWithdrawalsData{AuthData: a.baseData(r)}

	rows, err := pool.Query(r.Context(), `
		SELECT w.id, u.username, w.amount_piconero, w.xmr_address, w.status, w.created_at,
			w.velocity_hold_at IS NOT NULL AND w.velocity_acked_at IS NULL, w.velocity_acked_at IS NOT NULL
		FROM withdrawals w 
		JOIN vendors v ON v.id = w.vendor_id 
		JOIN users u ON u.id = v.user_id
		ORDER BY w.created_at DESC`)
	if err != nil {
		data.Error = "Could not load withdrawals"
	} else {
		defer rows.Close()
		for rows.Next() {
			var wd AdminWithdrawalView
			var id pgtype.UUID
			var created time.Time
			if err := rows.Scan(&id, &wd.VendorName, &wd.AmountPico, &wd.XmrAddress, &wd.Status, &created, &wd.Held, &wd.Acked); err == nil {
				wd.IDStr = uuidString(id)
				wd.CreatedAt = created.Format("2006-01-02 15:04")
				data.Withdrawals = append(data.Withdrawals, wd)
			}
		}
	}
	if pool != nil {
		if err := pool.QueryRow(r.Context(), `SELECT count(*) FROM withdrawals WHERE velocity_hold_at IS NOT NULL AND velocity_acked_at IS NULL`).Scan(&data.HeldCount); err != nil {
			log.Printf("server: held withdrawal count failed: %v", sanitizedErr(err))
		}
		pct, win := velocitySettings(r.Context(), pool)
		data.VelocityPct = strconv.FormatFloat(pct, 'f', -1, 64)
		data.VelocityWindowMin = strconv.Itoa(win)
		data.BudgetXMR = strconv.FormatFloat(float64(budgetPiconero(r.Context(), pool))/1e12, 'f', -1, 64)
	}
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		writeGenericError(w)
		return
	}
	a.renderAs(w, "admin_withdrawals", http.StatusOK, data)
}

func (a *App) handleAdminReviewWithdrawal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	status := r.FormValue("status")
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil || (status != "approved" && status != "paid" && status != "rejected") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	wid, ok := parseUUID(chi.URLParam(r, "id"))
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ws, ok := a.vendor.(WithdrawalStore)
	if !ok {
		writeGenericError(w)
		return
	}
	// U-107: velocity hold BEFORE the claim, so a held payout never enters the
	// claim/revert machinery. Acknowledgement is a separate admin action.
	if status == "paid" && a.velocityHoldCheck(ctx, wid) {
		http.Error(w, "payout exceeds the velocity threshold; acknowledge it first", http.StatusConflict)
		return
	}
	// CLAIM FIRST. ReviewWithdrawal is serialised and rejects terminal states, so
	// two concurrent/duplicate POSTs cannot both reach SendTransaction. Paying
	// before this guard is what allowed a double payout.
	if err := ws.ReviewWithdrawal(ctx, wid, *uid, status); err != nil {
		log.Printf("server: withdrawal review refused for %s: %v", uuidString(wid), err)
		http.Error(w, "withdrawal already finalized or cannot be reviewed", http.StatusConflict)
		return
	}
	if status == "paid" {
		// Money-side effects must survive client disconnect. The claim revert once
		// failed with "context canceled", stranding a withdrawal at 'paid' with no
		// tx and no legs; the same hazard applies to the post-broadcast ledger post.
		moneyCtx, moneyCancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer moneyCancel()

		wr, err := ws.GetWithdrawal(moneyCtx, wid)
		if err != nil || wr == nil {
			writeGenericError(w)
			return
		}
		pool, ok := a.deps.Pool.(*pgxpool.Pool)
		if !ok {
			writeGenericError(w)
			return
		}
		// F-08: the payout must run on moneyCtx. With the request ctx, a client
		// disconnect could cancel the RPC *after* Monero accepted it; the error
		// branch then reverts the claim to 'approved' and a second review would
		// broadcast a duplicate payout. Post-send failure handling (never revert)
		// stays exactly as before.
		// N-04: re-check availability UNDER the serialised claim; a dispute refund or fee
		// debit between approval and payout must refuse the send, not overdraw the ledger.
		var reservedNow int64
		if rerr := pool.QueryRow(moneyCtx, `SELECT COALESCE(SUM(amount_piconero),0) FROM withdrawals WHERE vendor_id=$1 AND status IN ('requested','approved') AND id <> $2`, wr.VendorID, wid).Scan(&reservedNow); rerr != nil {
			log.Printf("ALERT withdrawal: availability re-check failed for %s: %v", uuidString(wid), sanitizedErr(rerr))
			if _, rerr2 := pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved', reviewed_by=NULL, reviewed_at=NULL WHERE id=$1 AND status='paid'`, wid); rerr2 != nil {
				log.Printf("server: withdrawal claim revert failed for %s: %v", uuidString(wid), rerr2)
			}
			writeGenericError(w)
			return
		}
		if avail := VendorBalancePiconero(moneyCtx, pool, wr.VendorID) - reservedNow; wr.AmountPiconero > avail {
			log.Printf("ALERT withdrawal: payout refused for %s, amount %d exceeds available %d", uuidString(wid), wr.AmountPiconero, avail)
			if _, rerr2 := pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved', reviewed_by=NULL, reviewed_at=NULL WHERE id=$1 AND status='paid'`, wid); rerr2 != nil {
				log.Printf("server: withdrawal claim revert failed for %s: %v", uuidString(wid), rerr2)
			}
			http.Error(w, "vendor balance no longer covers this payout", http.StatusConflict)
			return
		}
		txh, serr := NewMoneroProvider().SendTransaction(moneyCtx, wr.XmrAddress, wr.AmountPiconero)
		if serr != nil && AmbiguousBroadcast(serr) {
			// U-02: coins MAY have moved; keep the claim terminal and reconcile manually.
			alertf("high", "ops", "withdrawal %s broadcast ambiguous (%v); claim stays paid, reconcile via wallet out-transfers", uuidString(wid), serr)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if serr != nil {
			// Nothing left the wallet: release the claim so it can be retried.
			if _, rerr := pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved', reviewed_by=NULL, reviewed_at=NULL WHERE id=$1 AND status='paid'`, wid); rerr != nil {
				log.Printf("server: withdrawal claim revert failed for %s: %v", uuidString(wid), rerr)
			}
			log.Printf("server: withdrawal payout failed for %s: %v", uuidString(wid), serr)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		// Funds are gone: never revert the claim from here on.
		if _, err := pool.Exec(moneyCtx, `UPDATE withdrawals SET tx_hash=$2 WHERE id=$1`, wid, txh); err != nil {
			log.Printf("server: withdrawal tx record failed for %s: %v", uuidString(wid), err)
		}
		var txref pgtype.UUID
		_ = pool.QueryRow(moneyCtx, `SELECT gen_random_uuid()`).Scan(&txref)
		if err := NewLedgerService(pool).RecordLedgerTx(moneyCtx, txref, "withdraw:"+uuidString(wid), nil, "vendor withdrawal paid", []LedgerLeg{
			{AccountName: vendorAccountName(wr.VendorID), AmountPiconero: wr.AmountPiconero, Direction: "debit"},
			{AccountName: "escrow", AmountPiconero: wr.AmountPiconero, Direction: "credit"},
		}); err != nil {
			log.Printf("server: withdrawal ledger post failed for %s (tx %s) — RECONCILE MANUALLY: %v", uuidString(wid), txh, err)
		}
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "withdrawal."+status, "withdrawals:"+uuidString(wid), "{}")
	}
	http.Redirect(w, r, "/admin/withdrawals", http.StatusSeeOther)
}
