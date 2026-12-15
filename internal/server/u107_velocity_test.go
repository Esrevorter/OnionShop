package server

import (
	"os"
	"strings"
	"testing"
)

// U-107: the threshold math, exhaustively, with no I/O so CI always runs it.
func TestU107VelocityHeld(t *testing.T) {
	cases := []struct {
		name                   string
		spent, amount, balance int64
		pct                    float64
		want                   bool
	}{
		{"well under", 0, 1, 1000, 10, false},
		{"exactly at threshold is not over", 0, 100, 1000, 10, false},
		{"one piconero over", 0, 101, 1000, 10, true},
		{"window spend pushes it over", 90, 20, 1000, 10, true},
		{"window spend still under", 50, 40, 1000, 10, false},
		{"zero balance fails closed", 0, 1, 0, 10, true},
		{"negative balance fails closed", 0, 1, -5, 10, true},
		{"no amount is never held", 999, 0, 1000, 10, false},
		{"whole wallet allowed at 100", 0, 1000, 1000, 100, false},
	}
	for _, c := range cases {
		if got := velocityHeld(c.spent, c.amount, c.balance, c.pct); got != c.want {
			t.Fatalf("U-107: %s => %v, want %v", c.name, got, c.want)
		}
	}
}

// Source pins: hold BEFORE the serialised claim, ACK never sends, single-shot,
// friction-gated and audited, both routes registered.
func TestU107VelocityWiringPinned(t *testing.T) {
	b, err := os.ReadFile("withdrawal_handlers.go")
	if err != nil {
		t.Fatalf("U-107: read handlers: %v", err)
	}
	s := string(b)
	// U-109: an Index() pin was VACUOUS — prefixing `false &&` left the substring at
	// the same offset, so a dead guard still passed. Pin the whole guard line, and
	// still assert it precedes the serialised claim.
	guard := `if status == "paid" && a.velocityHoldCheck(ctx, wid) {`
	hold := strings.Index(s, guard)
	claim := strings.Index(s, "ws.ReviewWithdrawal(ctx, wid, *uid, status)")
	if hold < 0 {
		t.Fatal("U-107: the payout velocity guard line is missing or altered")
	}
	if claim < 0 || hold > claim {
		t.Fatal("U-107: the velocity hold must run BEFORE the serialised paid-claim")
	}
	for _, need := range []string{
		`"/admin/withdrawals/{id}/ack-velocity"`,
		`"/admin/withdrawals/velocity-settings"`,
	} {
		if !strings.Contains(s, need) {
			t.Fatalf("U-107: route %s not registered", need)
		}
	}
	v, err := os.ReadFile("withdraw_velocity.go")
	if err != nil {
		t.Fatalf("U-107: read velocity file: %v", err)
	}
	vs := string(v)
	i := strings.Index(vs, "func (a *App) handleAdminAckWithdrawalVelocity(")
	j := strings.Index(vs[i:], "\n}\n")
	ack := vs[i : i+j]
	if strings.Contains(ack, "SendTransaction") {
		t.Fatal("U-107: the ACK handler must NEVER send")
	}
	// U-113: privileged admin actions use CSRF + honeypot + audit, NOT CAPTCHA.
	// TestPrivilegedHandlersDoNotRequireCaptcha enforces that; an earlier pin here
	// demanded friction because it copied the STAFF-facing ticket pattern.
	if strings.Contains(ack, "requireFriction") {
		t.Fatal("U-113: privileged ACK must NOT gate on CAPTCHA/friction")
	}
	if !strings.Contains(ack, "honeypotTriggered(r)") || !strings.Contains(ack, "AuditAppend") {
		t.Fatal("U-113: ACK must be honeypot-checked and audited")
	}
	tmpl, err := os.ReadFile("../../web/templates/page_admin_withdrawals.html")
	if err != nil {
		t.Fatalf("U-113: read withdrawals template: %v", err)
	}
	ts := string(tmpl)
	ai := strings.Index(ts, "/ack-velocity")
	if ai < 0 {
		t.Fatal("U-113: ACK form missing from the template")
	}
	seg := ts[ai:]
	if e := strings.Index(seg, "</form>"); e > 0 {
		seg = seg[:e]
	}
	if !strings.Contains(seg, `name="csrf_token"`) {
		t.Fatal("U-113: the ACK form must post a csrf_token")
	}
	if strings.Contains(seg, `template "friction"`) {
		t.Fatal("U-113: the ACK form must not render the friction/CAPTCHA partial")
	}
	if !strings.Contains(ack, "velocity_acked_at IS NULL") {
		t.Fatal("U-107: ACK must be single-shot")
	}
}

// U-109: the hold must actually change DB state, not merely exist in source. The
// post-ack call returning false is the control: it proves the earlier true came from
// the threshold path rather than an early return on a missing store or pool.
func TestU109VelocityHoldWritesAndAckReleases(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	var wid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1, 999999999999, '4TEST', 'approved') RETURNING id::text`, vid).Scan(&wid); err != nil {
		t.Fatalf("U-109: seed withdrawal: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)) })

	app := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{Pool: pool, Sm: newTestSessions(t)})
	// a.vendor is set by RegisterCatalogRoutes in production; the test router only
	// calls newApp, so wire the same store explicitly rather than letting the hold
	// take a silent early return.
	app.vendor = NewPGCatalogStore(pool)
	w := parseUUIDMust(t, wid)

	if !app.velocityHoldCheck(ctx, w) {
		t.Fatal("U-109: an over-threshold payout was NOT held")
	}
	var held bool
	if err := pool.QueryRow(ctx, `SELECT velocity_hold_at IS NOT NULL FROM withdrawals WHERE id=$1`, w).Scan(&held); err != nil {
		t.Fatalf("U-109: read hold: %v", err)
	}
	if !held {
		t.Fatal("U-109: hold returned true but velocity_hold_at was never written")
	}
	var st string
	if err := pool.QueryRow(ctx, `SELECT status FROM withdrawals WHERE id=$1`, w).Scan(&st); err != nil {
		t.Fatalf("U-109: read status: %v", err)
	}
	if st != "approved" {
		t.Fatalf("U-109: hold changed status to %q; it must stay 'approved' and never claim", st)
	}

	if _, err := pool.Exec(ctx, `UPDATE withdrawals SET velocity_acked_at=now() WHERE id=$1`, w); err != nil {
		t.Fatalf("U-109: ack: %v", err)
	}
	if app.velocityHoldCheck(ctx, w) {
		t.Fatal("U-109: an acknowledged payout is still held — the earlier hold may have been an early return, not the threshold")
	}
}

// U-116: the window must measure PAYOUT time. All three fixtures were CREATED five
// days ago, so a created_at/updated_at-keyed window would count none of them. Only
// the recently-paid row and the unknown-time row may count.
func TestU116VelocityWindowKeysOnPayoutTime(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	base, err := velocityWindowSpent(ctx, pool, 1440)
	if err != nil {
		t.Fatalf("U-116: baseline sum: %v", err)
	}
	seed := func(amount int64, reviewed string) string {
		var id string
		q := `INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status, created_at, updated_at)
		      VALUES ($1,$2,'4TEST','paid', now() - interval '5 days', now() - interval '5 days') RETURNING id::text`
		if reviewed != "" {
			q = `INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status, created_at, updated_at, reviewed_at)
			      VALUES ($1,$2,'4TEST','paid', now() - interval '5 days', now() - interval '5 days', ` + reviewed + `) RETURNING id::text`
		}
		if err := pool.QueryRow(ctx, q, vid, amount).Scan(&id); err != nil {
			t.Fatalf("U-116: seed %d: %v", amount, err)
		}
		return id
	}
	ids := []string{
		seed(1000, "now()"),                     // paid now -> counts
		seed(2000, "now() - interval '3 days'"), // paid 3 days ago -> outside 1-day window
		seed(4000, ""),                          // paid, reviewed_at NULL -> unknown, counts
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, parseUUIDMust(t, id))
		}
	})
	got, err := velocityWindowSpent(ctx, pool, 1440)
	if err != nil {
		t.Fatalf("U-116: sum: %v", err)
	}
	if delta := got - base; delta != 5000 {
		t.Fatalf("U-116: window delta = %d, want 5000 (recently-paid 1000 + unknown-time 4000); a creation-time window would give 0", delta)
	}
}
