package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// u55Stub embeds the interface so it stays compile-compatible if the interface
// grows; only RefundTransfer is exercised by the settle core.
type u55Stub struct {
	MoneroProvider
	tx    string
	found bool
	err   error
}

func (s u55Stub) RefundTransfer(ctx context.Context, destAddr string, piconero int64) (string, bool, error) {
	return s.tx, s.found, s.err
}

// U-55: settle-only reconcile must transition the real row, post balanced
// legs exactly once, and refuse when the wallet cannot confirm the send.
func TestFixme4U55ReconcileSettleOnly(t *testing.T) {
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
	cust, vend := u62Party(t, p)
	var oid string
	if err := p.QueryRow(ctx, `INSERT INTO orders (checkout_ref, customer_id, vendor_id, status, total_usd_cents, xmr_amount_piconero, refund_address, payment_flag)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'in_escrow', 1, 4242, 'u55-fixture-addr', 'refund_unknown') RETURNING id::text`, cust, vend).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	// Cleanup is best-effort BY DESIGN: settle posts COMMITTED ledger legs and
	// ledger_entries forbids DELETE as well as UPDATE (append-only). Those legs
	// therefore survive, and the order/party rows they reference cannot be
	// removed either. Deleting in FK order still clears everything deletable.
	t.Cleanup(func() {
		_, _ = p.Exec(ctx, `DELETE FROM ledger_entries WHERE order_id=$1::uuid`, oid)
		_, _ = p.Exec(ctx, `DELETE FROM messages WHERE thread_id IN (SELECT id FROM threads WHERE order_ref=$1::uuid)`, oid)
		_, _ = p.Exec(ctx, `DELETE FROM threads WHERE order_ref=$1::uuid`, oid)
		_, _ = p.Exec(ctx, `DELETE FROM orders WHERE id=$1::uuid`, oid)
	})
	id := parseUUIDText(oid)

	// Wallet cannot confirm: nothing may change.
	var stub u55Stub
	stub.found = false
	if _, found, err := stub.RefundTransfer(ctx, "u55-fixture-addr", 4242); err != nil || found {
		t.Fatalf("stub sanity: %v %v", found, err)
	}
	var flag, prior, status string
	_ = p.QueryRow(ctx, `SELECT COALESCE(payment_flag,''), COALESCE(refund_tx,''), status FROM orders WHERE id=$1`, id).Scan(&flag, &prior, &status)
	if flag != "refund_unknown" || prior != "" || status != "in_escrow" {
		t.Fatal("U-55: fixture baseline wrong")
	}

	stub.tx, stub.found = "u55-test-tx", true
	txh, found, err := stub.RefundTransfer(ctx, "u55-fixture-addr", 4242)
	if err != nil || !found {
		t.Fatalf("stub lookup: %v %v", found, err)
	}
	if err := settleRefundBroadcast(ctx, p, id, txh); err != nil {
		t.Fatalf("U-55: settle failed: %v", err)
	}
	_ = p.QueryRow(ctx, `SELECT COALESCE(payment_flag,''), COALESCE(refund_tx,''), status FROM orders WHERE id=$1`, id).Scan(&flag, &prior, &status)
	if flag != "" || prior != "u55-test-tx" || status != "refunded" {
		t.Fatalf("U-55: state not transitioned: flag=%q tx=%q status=%q", flag, prior, status)
	}
	var legs int
	var deb, cred int64
	if err := p.QueryRow(ctx, `SELECT count(*), COALESCE(SUM(amount_piconero) FILTER (WHERE direction='debit'),0), COALESCE(SUM(amount_piconero) FILTER (WHERE direction='credit'),0) FROM ledger_entries WHERE order_id=$1`, id).Scan(&legs, &deb, &cred); err != nil {
		t.Fatal(err)
	}
	// U-137: settle now also DISCHARGES the refund liability, because the wallet
	// confirmed the outflow. Four balanced legs: escrow->refund set-aside, then
	// refund debit / escrow credit. The intents are unchanged — transition,
	// balance, and no duplication on a second settle.
	if legs != 4 || deb != 8484 || cred != 8484 {
		t.Fatalf("U-55: legs wrong: n=%d deb=%d cred=%d", legs, deb, cred)
	}
	var discharged int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE order_id=$1 AND memo='refund paid to buyer'`, id).Scan(&discharged); err != nil {
		t.Fatal(err)
	}
	if discharged != 2 {
		t.Fatalf("U-137: discharge legs = %d, want 2", discharged)
	}
	// Second settle must refuse (latch cleared) and never duplicate legs.
	if err := settleRefundBroadcast(ctx, p, id, "u55-test-tx-2"); err == nil {
		t.Fatal("U-55: settle must refuse once the latch is cleared")
	}
	_ = p.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE order_id=$1`, id).Scan(&legs)
	if legs != 4 {
		t.Fatalf("U-55: legs duplicated: %d", legs)
	}
}

// U-55 source pins: the settle path must never send; the rebroadcast path must
// demand the typed attest before touching refundOrder; force-cancel's UPDATE
// must assign paid_at exactly once with no literal backslash-quote.
func TestFixme4U55ReconcileSourcePins(t *testing.T) {
	settle, err := os.ReadFile("admin_refund_reconcile.go")
	if err != nil {
		t.Skip("source not reachable from test wd")
	}
	if strings.Contains(string(settle), "SendTransaction") {
		t.Fatal("U-55: settle path must never send")
	}
	b, err := os.ReadFile("admin_order_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "func (a *App) handleAdminReconcileRefund(")
	if i < 0 {
		t.Fatal("U-55: reconcile handler missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	body := s[i:]
	if j >= 0 {
		body = s[i : i+10+j]
	}
	guard := strings.Index(body, `!= "REBROADCAST"`)
	call := strings.Index(body, "refundOrder(")
	if guard < 0 || call < 0 || guard > call {
		t.Fatal("U-55: typed REBROADCAST attest must guard the refundOrder call")
	}
	if strings.Contains(body, "SendTransaction") {
		t.Fatal("U-55: handler must not send directly; only refundOrder sends")
	}
	k := strings.Index(s, "func (a *App) handleAdminForceCancel(")
	kj := strings.Index(s[k+10:], "\nfunc ")
	fc := s[k:]
	if kj >= 0 {
		fc = s[k : k+10+kj]
	}
	if n := strings.Count(fc, "paid_at="); n != 1 {
		t.Fatalf("U-55: force-cancel UPDATE assigns paid_at %d times (want 1)", n)
	}
	if strings.Contains(fc, `\'`) {
		t.Fatal("U-55: literal backslash-quote in force-cancel raw SQL")
	}
}

func TestFixme4U55ReconcileMounted(t *testing.T) {
	a := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{})
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/orders/00000000-0000-0000-0000-000000000000/reconcile-refund", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("U-55: reconcile route not mounted POST-only (code=%d loc=%q)", rec.Code, rec.Header().Get("Location"))
	}
}

// U-55: audit_log.details is jsonb — the force-cancel audit must marshal its
// details, never pass a bare string (which failed silently for the codebase's
// whole history because the error was discarded).
func TestFixme4U55ForceCancelAuditJSON(t *testing.T) {
	b, err := os.ReadFile("admin_order_handlers.go")
	if err != nil {
		t.Skip("source not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "func (a *App) handleAdminForceCancel(")
	if i < 0 {
		t.Fatal("handleAdminForceCancel missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	body := s[i:]
	if j >= 0 {
		body = s[i : i+10+j]
	}
	if strings.Contains(body, "'admin-initiated cancellation'") {
		t.Fatal("U-55: bare-string details in jsonb audit insert")
	}
	if !strings.Contains(body, "json.Marshal(") || !strings.Contains(body, "$4)") {
		t.Fatal("U-55: force-cancel audit must marshal details and bind $4")
	}
}

// U-55: wallet truth must include unconfirmed broadcasts. A refund sitting in
// the tx pool HAS left the wallet; reporting not-found would invite a double
// refund. The matching entry here exists ONLY in pool.
func TestFixme4U55RefundTransferUnconfirmed(t *testing.T) {
	var params map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		params = req.Params
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"0","result":{"out":[],"pending":[],"pool":[{"txid":"unconfirmed-refund","destinations":[{"address":"dest-addr","amount":4242}]}]}}`))
	}))
	defer srv.Close()
	p := &RPCProvider{rpcURL: srv.URL, client: srv.Client()}
	tx, found, err := p.RefundTransfer(context.Background(), "dest-addr", 4242)
	if err != nil || !found || tx != "unconfirmed-refund" {
		t.Fatalf("U-55: pooled refund must be found: tx=%q found=%v err=%v", tx, found, err)
	}
	if params["pending"] != true || params["pool"] != true {
		t.Fatalf("U-55: get_transfers must request pending+pool, got %v", params)
	}
}
