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

func vendorAccountName(vendorID pgtype.UUID) string { return "vendor_" + uuidString(vendorID) }

func ensureVendorAccount(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) (int, error) {
	name := vendorAccountName(vendorID)
	_, err := pool.Exec(ctx, `INSERT INTO accounts (name, kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, name)
	if err != nil {
		return 0, fmt.Errorf("server: ensure vendor account: %w", err)
	}
	var id int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name=$1`, name).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

// platformFee computes the commission in piconero, flooring. Split the division
// so piconero*bps cannot overflow int64 on large amounts.
func platformFee(piconero, bps int64) int64 {
	if piconero <= 0 || bps <= 0 {
		return 0
	}
	if bps > 10000 {
		bps = 10000
	}
	q, r := piconero/10000, piconero%10000
	return q*bps + (r*bps)/10000
}

// PostEscrowRelease moves escrow to the vendor, taking the commission that was
// LOCKED on the order at checkout. Three balanced legs when a fee applies:
// escrow debit total, vendor credit net, platform_fee credit fee. Never applied
// to refunds. Per-leg idempotency keys make a repeated release a no-op.
func PostEscrowRelease(ctx context.Context, pool *pgxpool.Pool, vendorID, orderID pgtype.UUID, piconero int64) error {
	if piconero <= 0 {
		return nil
	}
	accID, err := ensureVendorAccount(ctx, pool, vendorID)
	if err != nil {
		return err
	}
	var escrowID int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='escrow'`).Scan(&escrowID); err != nil {
		return err
	}
	var bps int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(platform_fee_bps,0) FROM orders WHERE id=$1`, orderID).Scan(&bps); err != nil {
		return fmt.Errorf("server: platform fee lookup: %w", err)
	}
	fee := platformFee(piconero, bps)
	net := piconero - fee
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	if fee > 0 {
		var feeID int
		if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='platform_fee'`).Scan(&feeID); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
			VALUES ($1,'release:'||cast($2 as text), $3, $4, 'debit', cast($2 as uuid), 'escrow released'),
			       ($1,'vendor-credit:'||cast($2 as text), $5, $6, 'credit', cast($2 as uuid), 'vendor balance credited (net of platform fee)'),
			       ($1,'platform-fee:'||cast($2 as text), $7, $8, 'credit', cast($2 as uuid), 'platform commission')
			ON CONFLICT (idempotency_key) DO NOTHING`,
			txref, orderID, escrowID, piconero, accID, net, feeID, fee); err != nil {
			return fmt.Errorf("server: post release with fee: %w", err)
		}
		return nil
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'release:'||cast($2 as text), $3, $4, 'debit', cast($2 as uuid), 'escrow released to vendor'),
		       ($1,'vendor-credit:'||cast($2 as text), $5, $4, 'credit', cast($2 as uuid), 'vendor balance credited')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, orderID, escrowID, piconero, accID); err != nil {
		return fmt.Errorf("server: post release: %w", err)
	}
	return nil
}

func PostEscrowRefund(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, piconero int64) error {
	if piconero <= 0 {
		return nil
	}
	var escrowID, refundID int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='escrow'`).Scan(&escrowID); err != nil {
		return err
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='refund'`).Scan(&refundID); err != nil {
		return err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'refund:'||cast($2 as text), $3, $4, 'debit', cast($2 as uuid), 'escrow released for refund'),
		       ($1,'refund-pool:'||cast($2 as text), $5, $4, 'credit', cast($2 as uuid), 'refund returned to pool')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, orderID, escrowID, piconero, refundID)
	if err != nil {
		return fmt.Errorf("server: post refund: %w", err)
	}
	return nil
}

func VendorBalancePiconero(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) int64 {
	var bal int64
	if serr := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_piconero) FILTER (WHERE direction='credit'),0)
		     - COALESCE(SUM(amount_piconero) FILTER (WHERE direction='debit'),0)
		FROM ledger_entries
		WHERE account_id = (SELECT id FROM accounts WHERE name=$1)`,
		vendorAccountName(vendorID)).Scan(&bal); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	return bal
}

func VendorPendingPiconero(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) int64 {
	var v int64
	if serr := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(xmr_amount_piconero),0) FROM orders
		WHERE vendor_id=$1 AND status IN ('in_escrow','shipped','disputed')`, vendorID).Scan(&v); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	return v
}

type LedgerRow struct {
	Memo      string
	Direction string
	Amount    int64
	CreatedAt string
}

func VendorLedgerHistory(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID, limit int) []LedgerRow {
	rows, err := pool.Query(ctx, `
		SELECT memo, direction, amount_piconero, created_at
		FROM ledger_entries
		WHERE account_id = (SELECT id FROM accounts WHERE name=$1)
		ORDER BY created_at DESC LIMIT $2`, vendorAccountName(vendorID), limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LedgerRow
	for rows.Next() {
		var l LedgerRow
		var created time.Time
		if err := rows.Scan(&l.Memo, &l.Direction, &l.Amount, &created); err == nil {
			l.CreatedAt = created.Format("2006-01-02 15:04")
			out = append(out, l)
		}
	}
	return out
}

type WalletData struct {
	PlatformFeeBps         int64
	CommissionPaidPiconero int64
	AuthData
	IsVendor        bool
	BalancePiconero int64
	PendingPiconero int64
	History         []LedgerRow
}

func (a *App) registerWalletRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor")
	r.Method(http.MethodGet, "/wallet", anyUser(http.HandlerFunc(a.handleWalletPage)))
}

func (a *App) handleWalletPage(w http.ResponseWriter, r *http.Request) {
	a.renderWalletPage(w, r, http.StatusOK, "", "")
}

// renderWalletPage is the single wallet renderer: ledger balance + history +
// a freshly minted challenge, so every POST re-render stays complete.
func (a *App) renderWalletPage(w http.ResponseWriter, r *http.Request, code int, errMsg, flash string) {
	data := WalletData{AuthData: a.baseData(r)}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		uid := CurrentUserID(r.Context(), a.sm)
		if uid != "" {
			if u, ok := parseUUID(uid); ok {
				var vid pgtype.UUID
				if err := pool.QueryRow(r.Context(), `SELECT id FROM vendors WHERE user_id=$1 AND approved`, u).Scan(&vid); err == nil {
					data.IsVendor = true
					data.BalancePiconero = VendorBalancePiconero(r.Context(), pool, vid)
					// Fee disclosure: show the current rate and the commission actually taken,
					// so the net wallet balance reconciles against gross sales.
					if serr := pool.QueryRow(r.Context(), `SELECT COALESCE((SELECT value FROM site_settings WHERE key='platform_fee_bps'),'0')::bigint`).Scan(&data.PlatformFeeBps); serr != nil {
						log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
					}
					if serr := pool.QueryRow(r.Context(), `
					SELECT COALESCE(SUM(l.amount_piconero),0)
					FROM ledger_entries l
					JOIN accounts a ON a.id=l.account_id
					JOIN orders o ON o.id=l.order_id
					WHERE a.name='platform_fee' AND o.vendor_id=$1`, vid).Scan(&data.CommissionPaidPiconero); serr != nil {
						log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
					}
					data.PendingPiconero = VendorPendingPiconero(r.Context(), pool, vid)
					data.History = VendorLedgerHistory(r.Context(), pool, vid, 20)
				}
			}
		}
	}
	data.Error, data.Flash = errMsg, flash
	if data.Captcha = a.newChallenge(w, r, "withdraw"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "wallet", code, data)
}

func pgtypeUUIDFromIface(v interface{}) pgtype.UUID {
	if u, ok := v.(pgtype.UUID); ok {
		return u
	}
	return pgtype.UUID{}
}

// PostRefundDischarge records that a refund has ACTUALLY left the wallet: the refund
// liability is settled (debit) and escrow is credited, matching the payout's shape.
// U-137: this is deliberately NOT inside PostEscrowRefund. adminDisputeResolve calls
// PostEscrowRefund with NO broadcast at all (no SendTransaction / refund_tx / provider
// in that function), so discharging there would mark unsent money as paid. Call this
// only from the three confirmed post-broadcast sites. Keys match the U-133 backfill
// exactly, so already-discharged orders are a no-op.
func PostRefundDischarge(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, piconero int64) error {
	var escrowID, refundID int
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='escrow'`).Scan(&escrowID); err != nil {
		return err
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name='refund'`).Scan(&refundID); err != nil {
		return err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'refund-paid:'||cast($2 as text)||':debit:refund', $3, $4, 'debit', cast($2 as uuid), 'refund paid to buyer'),
		       ($1,'refund-paid:'||cast($2 as text)||':credit:escrow', $5, $4, 'credit', cast($2 as uuid), 'refund paid to buyer')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, orderID, refundID, piconero, escrowID); err != nil {
		return fmt.Errorf("server: post refund discharge: %w", err)
	}
	return nil
}
