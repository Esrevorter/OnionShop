package server

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-33: a paid withdrawal without ledger legs must be caught by the invariant,
// raise a critical operator alert, and disappear once the legs exist.
func TestFixme4U33WithdrawalLegsInvariant(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	ctx := context.Background()
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	t.Cleanup(p.Close)
	_, vid := u62Party(t, p)
	if _, err := p.Exec(ctx, `INSERT INTO accounts (name,kind) VALUES ('vendor_'||$1,'liability') ON CONFLICT (name) DO NOTHING`, vid); err != nil {
		t.Fatalf("U-33: vendor account: %v", err)
	}
	t.Cleanup(func() { _, _ = p.Exec(ctx, `DELETE FROM accounts WHERE name='vendor_'||$1`, vid) })
	base, err := UnledgeredPaidWithdrawals(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	var wid string
	if err := p.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1::uuid, 12345, '44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A', 'paid')
		RETURNING id::text`, vid).Scan(&wid); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1::uuid`, wid) }()
	n, err := UnledgeredPaidWithdrawals(ctx, p)
	if err != nil || n != base+1 {
		t.Fatalf("U-33: drift not caught: n=%d base=%d err=%v", n, base, err)
	}
	SetAlertPool(p)
	defer SetAlertPool(nil)
	checkMoneyInvariants(ctx, p, nil)
	var alerts int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM operator_alerts WHERE severity='critical' AND message LIKE '%no ledger legs%'`).Scan(&alerts); err != nil || alerts < 1 {
		t.Fatalf("U-33: invariant did not raise critical alert: %d %v", alerts, err)
	}
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM operator_alerts WHERE message LIKE '%no ledger legs%'`) }()
	var acct int
	if err := p.QueryRow(ctx, `SELECT id FROM accounts WHERE name='vendor_'||$1`, vid).Scan(&acct); err != nil {
		t.Fatalf("U-33: own vendor account missing: %v", err)
	}
	// The balance trigger fires per statement: both legs must post atomically.
	if _, err := p.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, memo)
		VALUES ($1::uuid, $2, $3, 12345, 'debit', 'U-33 regression leg'),
		       ($1::uuid, $4, $3, 12345, 'credit', 'U-33 regression leg')`,
		wid, "withdraw:"+wid+":debit", acct, "withdraw:"+wid+":credit"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = p.Exec(ctx, `DELETE FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1||':%'`, wid)
	}()
	n, err = UnledgeredPaidWithdrawals(ctx, p)
	if err != nil || n != base {
		t.Fatalf("U-33: healed drift still reported: n=%d base=%d err=%v", n, base, err)
	}
}
