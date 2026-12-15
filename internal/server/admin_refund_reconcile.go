package server

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// settleRefundBroadcast records a refund the wallet ALREADY sent and posts the
// durable effects, mirroring refundOrder's post-send path. It never sends: the
// caller must have verified the out-transfer against the wallet first.
func settleRefundBroadcast(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, txHash string) error {
	if txHash == "" {
		return fmt.Errorf("settle requires the wallet tx hash")
	}
	var pico int64
	var status, flag, prior string
	if err := pool.QueryRow(ctx, `SELECT xmr_amount_piconero, status, COALESCE(payment_flag,''), COALESCE(refund_tx,'') FROM orders WHERE id=$1`, orderID).Scan(&pico, &status, &flag, &prior); err != nil {
		return err
	}
	if flag != "refund_unknown" || prior != "" || status != "in_escrow" {
		return fmt.Errorf("order is not in the ambiguous-refund state")
	}
	if _, err := pool.Exec(ctx, `UPDATE orders SET refund_tx=$1, payment_flag=NULL, updated_at=now() WHERE id=$2 AND payment_flag='refund_unknown'`, txHash, orderID); err != nil {
		return err
	}
	if err := PostEscrowRefund(ctx, pool, orderID, pico); err != nil {
		return err
	}
	if err := PostRefundDischarge(ctx, pool, orderID, pico); err != nil {
		return err
	}
	restoreOrderStock(ctx, pool, orderID)
	if err := notifyOrderEvent(ctx, pool, orderID, "refunded", ""); err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status='in_escrow'`, orderID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("order status changed concurrently")
	}
	return nil
}
