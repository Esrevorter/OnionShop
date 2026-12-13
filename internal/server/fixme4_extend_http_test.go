package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-60: the buyer's extend FORM must add seven days to the remaining window.
// This covers the HTTP path (router -> CSRF -> friction -> handler -> SQL guard)
// that the store-layer test cannot. Fully self-fixturing: it creates its own
// user, vendor and orders, so it passes on a schema-only database and can never
// go green by finding no fixtures.
func TestFixme4U60ExtendHTTPAddsSevenDays(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset — DB-backed HTTP regression not enforced")
	}
	// .env must never leak into the test process: ONION_GATE would intercept the
	// GET and APP_ENV/CAPTCHA_TEXT_ALT change handler behaviour.
	for _, k := range []string{"ONION_GATE", "APP_ENV", "CAPTCHA_TEXT_ALT"} {
		if v := os.Getenv(k); v != "" {
			t.Fatalf("U-60: %s=%q is set in the test environment (.env leaked?)", k, v)
		}
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("database unreachable: %v", err)
	}
	t.Cleanup(pool.Close)

	suffix := time.Now().UnixNano()
	var buyerID, vendorID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role)
		VALUES ($1,'u60-not-a-real-hash','customer') RETURNING id::text`,
		fmt.Sprintf("u60buyer%d", suffix)).Scan(&buyerID); err != nil {
		t.Fatalf("U-60: buyer fixture: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1::uuid`, buyerID) })
	if err := pool.QueryRow(ctx, `INSERT INTO vendors (user_id, shop_name, approved)
		VALUES ($1::uuid,$2,true) RETURNING id::text`,
		buyerID, fmt.Sprintf("u60shop%d", suffix)).Scan(&vendorID); err != nil {
		t.Fatalf("U-60: vendor fixture: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vendors WHERE id=$1::uuid`, vendorID) })

	mkOrder := func(days int) string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO orders
			(checkout_ref,customer_id,vendor_id,status,total_usd_cents,xmr_amount_piconero,
			 shipped_at,auto_release_at,extended)
			VALUES (gen_random_uuid(),$1::uuid,$2::uuid,'shipped',1,1,now(),
			        now() + make_interval(days => $3::int),false) RETURNING id::text`,
			buyerID, vendorID, days).Scan(&id); err != nil {
			t.Fatalf("U-60: order fixture: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE thread_id IN (SELECT id FROM threads WHERE order_ref=$1::uuid)`, id)
			_, _ = pool.Exec(ctx, `DELETE FROM threads WHERE order_ref=$1::uuid`, id)
			_, _ = pool.Exec(ctx, `DELETE FROM ledger_entries WHERE order_id=$1::uuid`, id)
			_, _ = pool.Exec(ctx, `DELETE FROM orders WHERE id=$1::uuid`, id)
		})
		return id
	}
	deadline := func(id string) time.Time {
		var ts time.Time
		if err := pool.QueryRow(ctx, `SELECT auto_release_at FROM orders WHERE id=$1::uuid`, id).Scan(&ts); err != nil {
			t.Fatalf("U-60: read deadline: %v", err)
		}
		return ts
	}
	flag := func(id string) bool {
		var b bool
		if err := pool.QueryRow(ctx, `SELECT extended FROM orders WHERE id=$1::uuid`, id).Scan(&b); err != nil {
			t.Fatalf("U-60: read flag: %v", err)
		}
		return b
	}

	app := routerWithoutRateLimitForTest(t, Config{SecureCookies: false}, Deps{Pool: pool})
	capSvc, err := NewCaptchaService(nil, []byte("test-secret-test-secret"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.Abs(filepath.Join("..", "..", "web", "templates"))
	if err != nil {
		t.Fatal(err)
	}
	// A nil store makes RegisterAuthRoutesFull log-and-skip, leaving captcha unset.
	if err := app.RegisterAuthRoutes(NewPGAuthStore(pool), capSvc, nil, dir); err != nil {
		t.Fatalf("U-60: register routes: %v", err)
	}

	// Seed the session through the normal request path (scs has no out-of-request
	// setter), then replay its cookie — same pattern as middleware_test.go.
	seed := app.sm.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.sm.Put(r.Context(), userIDKey, buyerID)
		app.sm.Put(r.Context(), roleKey, "customer")
		app.sm.Put(r.Context(), createdKey, time.Now().UTC().Unix())
		w.WriteHeader(http.StatusOK)
	}))
	recSeed := httptest.NewRecorder()
	seed.ServeHTTP(recSeed, httptest.NewRequest(http.MethodGet, "/u60-seed", nil))
	c := newHTTPClient(app)
	for _, ck := range recSeed.Result().Cookies() {
		c.cookies[ck.Name] = ck.Value
	}
	if len(c.cookies) == 0 {
		t.Fatal("U-60: session seeding produced no cookie")
	}

	// A: 30 days remaining — the old rule replaced this with now+7 (a 23-day loss).
	a := mkOrder(30)
	before := deadline(a)
	rec, _ := postForm(t, app, "/orders/"+a, c, "/orders/"+a+"/extend", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("U-60: extend POST = %d, want 303 (body %q)", rec.Code, truncate(rec.Body.String()))
	}
	after := deadline(a)
	if d := after.Sub(before); d < 7*24*time.Hour-time.Second || d > 7*24*time.Hour+time.Second {
		t.Fatalf("U-60: form must add exactly 7 days, moved %s", d)
	}
	if !after.After(before) {
		t.Fatal("U-60: extension shortened the window")
	}
	if !flag(a) {
		t.Fatal("U-60: extended flag not set")
	}

	// B: a second submission must change nothing. Asserted by ROW STATE, not by
	// status: requireFriction grants a logged-in user a pass after the first
	// solve, so the second POST's status proves nothing either way.
	rec2, _ := postForm(t, app, "/orders/"+a, c, "/orders/"+a+"/extend", nil)
	if got := deadline(a); !got.Equal(after) {
		t.Fatalf("U-60: second submission moved the deadline (status %d): %s -> %s", rec2.Code, after, got)
	}
	if !flag(a) {
		t.Fatal("U-60: second submission cleared the extended flag")
	}

	// C: an overdue order must still buy a real week, not land in the past.
	b := mkOrder(-10)
	rec3, _ := postForm(t, app, "/orders/"+b, c, "/orders/"+b+"/extend", nil)
	if rec3.Code != http.StatusSeeOther {
		t.Fatalf("U-60: overdue extend = %d, want 303", rec3.Code)
	}
	if got := deadline(b); got.Before(time.Now().UTC().AddDate(0, 0, 7).Add(-time.Minute)) {
		t.Fatalf("U-60: overdue extension bought no time: %s", got)
	}
	if !flag(b) {
		t.Fatal("U-60: overdue extension not flagged")
	}
}
