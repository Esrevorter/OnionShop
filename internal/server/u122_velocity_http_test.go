package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-122: the hold-before-claim wiring, the ACK endpoint and the settings bounds were
// only ever asserted structurally. These drive the real router with an admin session
// and assert ROW STATE, because a POST's status alone proves nothing.
func u122AdminApp(t *testing.T, pool *pgxpool.Pool, adminUID string) (*App, *httpClient) {
	t.Helper()
	app := routerWithoutRateLimitForTest(t, Config{SecureCookies: false}, Deps{Pool: pool})
	capSvc, err := NewCaptchaService(nil, []byte("test-secret-test-secret"))
	if err != nil {
		t.Fatalf("U-122: captcha: %v", err)
	}
	dir, err := filepath.Abs(filepath.Join("..", "..", "web", "templates"))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.buildTemplates(dir); err != nil {
		t.Fatalf("U-122: templates: %v", err)
	}
	// In-package wiring, mirroring production: RegisterAuthRoutes would mount the
	// withdrawal routes itself and a second registration panics chi.
	app.auth = NewPGAuthStore(pool)
	app.vendor = NewPGCatalogStore(pool)
	app.captcha = capSvc
	app.RegisterWithdrawalRoutes(app.router, NewPGCatalogStore(pool))

	seed := app.sm.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.sm.Put(r.Context(), userIDKey, adminUID)
		app.sm.Put(r.Context(), roleKey, "admin")
		app.sm.Put(r.Context(), createdKey, time.Now().UTC().Unix())
		// RequirePGP2FA gates privileged roles on this session flag, which login
		// sets after a solved challenge. Seeding it represents a completed second
		// factor; the gate stays MOUNTED so the test walks the real path.
		app.sm.Put(r.Context(), "pgp_2fa_ok", true)
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	seed.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u122-seed", nil))
	c := newHTTPClient(app)
	for _, ck := range rec.Result().Cookies() {
		c.cookies[ck.Name] = ck.Value
	}
	if len(c.cookies) == 0 {
		t.Fatal("U-122: session seeding produced no cookie")
	}
	return app, c
}

// postAdmin GETs the queue for a fresh CSRF token, then POSTs. No CAPTCHA: privileged
// admin actions use CSRF + honeypot + audit, so postForm (which requires captcha
// fields) is the wrong helper here.
func postAdmin(t *testing.T, app *App, c *httpClient, path string, extra url.Values) *httptest.ResponseRecorder {
	t.Helper()
	recGet, body := c.get(t, "/admin/withdrawals")
	if recGet.Code != http.StatusOK {
		t.Fatalf("U-122: GET /admin/withdrawals = %d, want 200 (body %q)", recGet.Code, truncate(body))
	}
	form := url.Values{}
	form.Set("csrf_token", extractInput(t, body, "csrf_token"))
	for k, vs := range extra {
		for _, v := range vs {
			form.Add(k, v)
		}
	}
	return c.postForm(t, path, form)
}

func TestU122HeldPayoutRefusedOverHTTP(t *testing.T) {
	pool, ctx := moneyPool(t)
	adminUID, vendorID := u62Party(t, pool)
	// U-129: with a zero vendor balance the N-04 availability re-check refuses the send
	// even when the hold is disabled, so the mutation would be caught only by the missing
	// hold flag. Fund the vendor so the payout is AFFORDABLE and the hold is the only
	// thing stopping it — making "the hold prevents the send" a discriminating claim.
	// RecordLedgerTx resolves accounts by name and does NOT create them, so ensure first
	// (same pattern as wallet_ledger.go and the other ledger tests).
	acct := vendorAccountName(parseUUIDMust(t, vendorID))
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (name,kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, acct); err != nil {
		t.Fatalf("U-129: ensure account: %v", err)
	}
	var txref string
	_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&txref)
	if err := NewLedgerService(pool).RecordLedgerTx(ctx, parseUUIDMust(t, txref), "u129fund:"+vendorID, nil,
		"U-129 fixture: fund vendor so the payout is affordable", []LedgerLeg{
			{AccountName: acct, AmountPiconero: 2000000000000, Direction: "credit"},
			{AccountName: "escrow", AmountPiconero: 2000000000000, Direction: "debit"},
		}); err != nil {
		t.Fatalf("U-129: fund vendor: %v", err)
	}
	var wid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1, 1500000000000, '4TEST', 'approved') RETURNING id::text`, vendorID).Scan(&wid); err != nil {
		t.Fatalf("U-122: seed: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)) })
	app, c := u122AdminApp(t, pool, adminUID)

	rec := postAdmin(t, app, c, "/admin/withdrawals/"+wid+"/review", url.Values{"status": {"paid"}})
	var st string
	var txNull, held bool
	if err := pool.QueryRow(ctx, `SELECT status, tx_hash IS NULL, velocity_hold_at IS NOT NULL FROM withdrawals WHERE id=$1`,
		parseUUIDMust(t, wid)).Scan(&st, &txNull, &held); err != nil {
		t.Fatalf("U-122: read row: %v", err)
	}
	if st != "approved" {
		t.Fatalf("U-122: held payout reached status %q (http %d) — it must never be claimed", st, rec.Code)
	}
	if !txNull {
		t.Fatal("U-122: a held payout recorded a tx_hash — funds may have been sent")
	}
	if !held {
		t.Fatal("U-122: payout refused but velocity_hold_at was not set")
	}
	if rec.Code != http.StatusConflict {
		t.Fatalf("U-122: held payout http = %d, want 409", rec.Code)
	}
}

func TestU122AckIsSingleShotAndAudited(t *testing.T) {
	pool, ctx := moneyPool(t)
	adminUID, vendorID := u62Party(t, pool)
	var wid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status, velocity_hold_at)
		VALUES ($1, 5000, '4TEST', 'approved', now()) RETURNING id::text`, vendorID).Scan(&wid); err != nil {
		t.Fatalf("U-122: seed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE target=$1`, "withdrawal:"+wid)
		_, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid))
	})
	app, c := u122AdminApp(t, pool, adminUID)
	ackPath := "/admin/withdrawals/" + wid + "/ack-velocity"

	rec := postAdmin(t, app, c, ackPath, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("U-122: ack http = %d, want 303 (body %q)", rec.Code, truncate(rec.Body.String()))
	}
	var first string
	if err := pool.QueryRow(ctx, `SELECT velocity_acked_at::text FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)).Scan(&first); err != nil {
		t.Fatalf("U-122: read ack: %v", err)
	}
	if first == "" {
		t.Fatal("U-122: ack did not set velocity_acked_at")
	}
	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='withdrawal.velocity_ack' AND target=$1`, "withdrawal:"+wid).Scan(&audits); err != nil {
		t.Fatalf("U-122: read audit: %v", err)
	}
	if audits == 0 {
		t.Fatal("U-122: ack was not audited")
	}
	var st string
	var txNull bool
	if err := pool.QueryRow(ctx, `SELECT status, tx_hash IS NULL FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)).Scan(&st, &txNull); err != nil {
		t.Fatalf("U-122: read row: %v", err)
	}
	if st != "approved" || !txNull {
		t.Fatalf("U-122: ACK must never send: status=%q tx_null=%v", st, txNull)
	}

	rec2 := postAdmin(t, app, c, ackPath, nil)
	var second string
	if err := pool.QueryRow(ctx, `SELECT velocity_acked_at::text FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)).Scan(&second); err != nil {
		t.Fatalf("U-122: re-read ack: %v", err)
	}
	if second != first {
		t.Fatalf("U-122: second ack overwrote the timestamp (http %d): %s -> %s", rec2.Code, first, second)
	}
	if rec2.Code != http.StatusConflict {
		t.Fatalf("U-122: second ack http = %d, want 409", rec2.Code)
	}
}

func TestU122VelocitySettingsBounds(t *testing.T) {
	pool, ctx := moneyPool(t)
	adminUID, _ := u62Party(t, pool)
	read := func(k string) string {
		var v string
		_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key=$1`, k).Scan(&v)
		return v
	}
	pct0, win0 := read("withdraw_velocity_pct"), read("withdraw_velocity_window_min")
	bud0 := read("withdraw_daily_budget_piconero")
	t.Cleanup(func() {
		for k, v := range map[string]string{"withdraw_velocity_pct": pct0, "withdraw_velocity_window_min": win0, "withdraw_daily_budget_piconero": bud0} {
			_, _ = pool.Exec(ctx, `INSERT INTO site_settings (key,value,updated_at) VALUES ($1,$2,now())
				ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, k, v)
		}
	})
	app, c := u122AdminApp(t, pool, adminUID)
	path := "/admin/withdrawals/velocity-settings"
	// U-145: budget_xmr is now a required field. Every post must carry a VALID one,
	// otherwise these 400s come from the missing budget rather than the pct/window
	// bounds under test — which would make the assertions vacuous.
	for _, bad := range []url.Values{
		{"pct": {"0"}, "window_min": {"1440"}, "budget_xmr": {"10"}},
		{"pct": {"101"}, "window_min": {"1440"}, "budget_xmr": {"10"}},
		{"pct": {"abc"}, "window_min": {"1440"}, "budget_xmr": {"10"}},
		{"pct": {"10"}, "window_min": {"0"}, "budget_xmr": {"10"}},
		{"pct": {"10"}, "window_min": {"99999"}, "budget_xmr": {"10"}},
		{"pct": {"10"}, "window_min": {"1440"}, "budget_xmr": {"0"}},
		{"pct": {"10"}, "window_min": {"1440"}, "budget_xmr": {"abc"}},
	} {
		rec := postAdmin(t, app, c, path, bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("U-122: invalid settings %v accepted (http %d)", bad, rec.Code)
		}
		if got := read("withdraw_velocity_pct"); got != pct0 {
			t.Fatalf("U-122: invalid POST changed pct %s -> %s", pct0, got)
		}
		if got := read("withdraw_velocity_window_min"); got != win0 {
			t.Fatalf("U-122: invalid POST changed window %s -> %s", win0, got)
		}
	}
	rec := postAdmin(t, app, c, path, url.Values{"pct": {"25"}, "window_min": {"60"}, "budget_xmr": {"12.5"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("U-122: valid settings http = %d, want 303", rec.Code)
	}
	if got := read("withdraw_velocity_pct"); got != "25" {
		t.Fatalf("U-122: pct = %q, want 25", got)
	}
	if got := read("withdraw_velocity_window_min"); got != "60" {
		t.Fatalf("U-122: window = %q, want 60", got)
	}
	if got := read("withdraw_daily_budget_piconero"); got != "12500000000000" {
		t.Fatalf("U-145: budget = %q, want 12500000000000 (12.5 XMR)", got)
	}
}
