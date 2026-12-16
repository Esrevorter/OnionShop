package server

import (
	"context"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// payoutOutcome lets the HTTP handler and the drain cron share ONE money path.
// Duplicating claim/ledger logic is how double payouts happen, so the body lives
// here and callers only map the outcome to their own surface.
type payoutOutcome int

const (
	payoutSent        payoutOutcome = iota // tx recorded, legs posted
	payoutUnavailable                      // vendor balance no longer covers it; claim reverted
	payoutSendFailed                       // definite send failure; claim reverted, retryable
	payoutAmbiguous                        // coins MAY have moved; claim stays 'paid'
	payoutInternal                         // unreadable state; claim reverted where possible
)

// executePayout runs AFTER the serialised claim. It keeps F-08 (moneyCtx derived from
// context.Background so a client disconnect cannot cancel the RPC mid-broadcast) and
// the never-revert-after-send rule.
func executePayout(pool *pgxpool.Pool, ws WithdrawalStore, wid pgtype.UUID) payoutOutcome {
	// Money-side effects must survive client disconnect. The claim revert once
	// failed with "context canceled", stranding a withdrawal at 'paid' with no
	// tx and no legs; the same hazard applies to the post-broadcast ledger post.
	moneyCtx, moneyCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer moneyCancel()

	// U-190: record the ATTEMPT before any money can move. The drain retries only
	// rows carrying this stamp, so an admin's mere approval is never auto-paid. It
	// is deliberately NOT cleared by the claim revert below.
	if _, aerr := pool.Exec(moneyCtx, `UPDATE withdrawals SET payout_attempted_at=now() WHERE id=$1`, wid); aerr != nil {
		log.Printf("ALERT withdrawal: attempt stamp failed for %s: %v", uuidString(wid), sanitizedErr(aerr))
		if _, rerr := pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved', reviewed_by=NULL, reviewed_at=NULL WHERE id=$1 AND status='paid'`, wid); rerr != nil {
			log.Printf("server: withdrawal claim revert failed for %s: %v", uuidString(wid), rerr)
		}
		return payoutInternal
	}

	wr, err := ws.GetWithdrawal(moneyCtx, wid)
	if err != nil || wr == nil {
		return payoutInternal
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
		return payoutInternal
	}
	if avail := VendorBalancePiconero(moneyCtx, pool, wr.VendorID) - reservedNow; wr.AmountPiconero > avail {
		log.Printf("ALERT withdrawal: payout refused for %s, amount %d exceeds available %d", uuidString(wid), wr.AmountPiconero, avail)
		if _, rerr2 := pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved', reviewed_by=NULL, reviewed_at=NULL WHERE id=$1 AND status='paid'`, wid); rerr2 != nil {
			log.Printf("server: withdrawal claim revert failed for %s: %v", uuidString(wid), rerr2)
		}
		return payoutUnavailable
	}
	txh, serr := NewMoneroProvider().SendTransaction(moneyCtx, wr.XmrAddress, wr.AmountPiconero)
	if serr != nil && AmbiguousBroadcast(serr) {
		// U-02: coins MAY have moved; keep the claim terminal and reconcile manually.
		alertf("high", "ops", "withdrawal %s broadcast ambiguous (%v); claim stays paid, reconcile via wallet out-transfers", uuidString(wid), serr)
		return payoutAmbiguous
	}
	if serr != nil {
		// Nothing left the wallet: release the claim so it can be retried.
		if _, rerr := pool.Exec(moneyCtx, `UPDATE withdrawals SET status='approved', reviewed_by=NULL, reviewed_at=NULL WHERE id=$1 AND status='paid'`, wid); rerr != nil {
			log.Printf("server: withdrawal claim revert failed for %s: %v", uuidString(wid), rerr)
		}
		log.Printf("server: withdrawal payout failed for %s: %v", uuidString(wid), serr)
		return payoutSendFailed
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
	return payoutSent
}
