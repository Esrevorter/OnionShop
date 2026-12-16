package server

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// U-190: a signer-refused payout reverts to 'approved' and would otherwise wait for a
// human to click again — which defeats the autonomy the signer exists to preserve.
// This retries ONLY rows an admin already attempted (payout_attempted_at IS NOT NULL),
// so approval alone never becomes payment.
//
// It drives the SAME money path as the handler: velocity/budget checks, the serialised
// claim, then executePayout. A second implementation of claim/ledger logic is how
// double payouts happen.
var onceStartPayoutDrain sync.Once

const payoutDrainBatch = 20

func RunPayoutDrain(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return nil
	}
	ws := NewPGCatalogStore(pool)
	// velocityHoldCheck needs only deps.Pool and vendor; both are supplied here, so
	// every app-level guard applies to an automated retry exactly as to a click.
	a := &App{deps: Deps{Pool: pool}, vendor: ws}

	rows, err := pool.Query(ctx, `
		SELECT id::text FROM withdrawals
		WHERE status='approved' AND payout_attempted_at IS NOT NULL
		ORDER BY payout_attempted_at
		LIMIT $1`, payoutDrainBatch)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			ids = append(ids, s)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range ids {
		var wid pgtype.UUID
		if wid.Scan(s) != nil {
			continue
		}
		if a.velocityHoldCheck(ctx, wid) {
			continue // held: an admin must acknowledge; the drain never overrides
		}
		// NULL reviewer: reviewed_by is nullable, so no invented system actor.
		if err := ws.ReviewWithdrawal(ctx, wid, pgtype.UUID{}, "paid"); err != nil {
			continue // someone else claimed it, or it became terminal
		}
		switch executePayout(pool, ws, wid) {
		case payoutSent:
			log.Printf("server: payout drain paid %s", s)
		case payoutAmbiguous:
			// executePayout already raised the reconcile alert; the claim stays paid.
		default:
			alertOnce("info", "money", "payout-drain-deferred:"+s,
				"payout %s could not be sent yet; it stays approved and the drain retries automatically", s)
		}
	}
	return nil
}

func StartPayoutDrain(ctx context.Context, pool *pgxpool.Pool) {
	onceStartPayoutDrain.Do(func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := RunPayoutDrain(ctx, pool); err != nil {
					log.Printf("server: payout drain failed: %v", sanitizedErr(err))
				}
			}
		}
	})
}
