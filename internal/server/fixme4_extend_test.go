package server

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-58: an extension must ADD to the remaining window, never replace it.
func TestFixme4U58ExtendDeadlinePure(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	// The rehearsal defect: 33-day window, buyer extends on day 1.
	ship := now.AddDate(0, 0, -1)
	current := ship.AddDate(0, 0, 33)
	got := extendDeadline(now, current)
	if want := current.AddDate(0, 0, 7); !got.Equal(want) {
		t.Fatalf("U-58: day-1 extension must add 7 to the deadline: want %s got %s", want, got)
	}
	if !got.After(now.AddDate(0, 0, 7)) {
		t.Fatal("U-58: extension shortened the window to a week")
	}
	// Overdue: adding to a stale deadline would still be in the past.
	if got := extendDeadline(now, now.AddDate(0, 0, -10)); !got.Equal(now.AddDate(0, 0, 7)) {
		t.Fatalf("U-58: overdue extension must floor at now+7, got %s", got)
	}
	// No deadline yet.
	if got := extendDeadline(now, time.Time{}); !got.Equal(now.AddDate(0, 0, 7)) {
		t.Fatalf("U-58: missing deadline must yield now+7, got %s", got)
	}
	// Never shortens, for any remaining window.
	for _, d := range []int{-30, -1, 0, 1, 6, 7, 8, 33, 63} {
		cur := now.AddDate(0, 0, d)
		if next := extendDeadline(now, cur); next.Before(cur) || !next.After(now) {
			t.Fatalf("U-58: d=%d produced a shortening or a past deadline: %s", d, next)
		}
	}
	if escrowExtendDays != 7 {
		t.Fatalf("U-58: extension length changed to %d — update copy and pins deliberately", escrowExtendDays)
	}
}

// U-58: the real row must move by exactly +7 days, once.
func TestFixme4U58ExtendOrderDeadlineRow(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	ctx := context.Background()
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	defer p.Close()
	mk := func(deadline any) string {
		var id string
		if err := p.QueryRow(ctx, `
			INSERT INTO orders (checkout_ref,customer_id,vendor_id,status,total_usd_cents,xmr_amount_piconero,shipped_at,auto_release_at,extended)
			SELECT gen_random_uuid(),customer_id,vendor_id,'shipped',1,1,now(),$1,false FROM orders LIMIT 1 RETURNING id::text`, deadline).Scan(&id); err != nil {
			t.Fatalf("U-58: fixture needs an existing order to borrow FKs: %v", err)
		}
		t.Cleanup(func() { p.Exec(ctx, `DELETE FROM orders WHERE id=$1::uuid`, id) })
		return id
	}
	read := func(id string) time.Time {
		var ts time.Time
		if err := p.QueryRow(ctx, `SELECT auto_release_at FROM orders WHERE id=$1::uuid`, id).Scan(&ts); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	now := time.Now().UTC()
	id := mk(now.AddDate(0, 0, 30))
	before := read(id)
	next, ok, err := extendOrderDeadline(ctx, p, parseUUIDText(id), now)
	if err != nil || !ok {
		t.Fatalf("U-58: extension refused: ok=%v err=%v", ok, err)
	}
	after := read(id)
	if d := after.Sub(before); d < 7*24*time.Hour-time.Millisecond || d > 7*24*time.Hour+time.Millisecond {
		t.Fatalf("U-58: row must move by exactly +7d, moved %s", d)
	}
	if after.Sub(next) > time.Millisecond || next.Sub(after) > time.Millisecond {
		t.Fatalf("U-58: returned deadline disagrees with the row: %s vs %s", next, after)
	}
	var ext bool
	_ = p.QueryRow(ctx, `SELECT extended FROM orders WHERE id=$1::uuid`, id).Scan(&ext)
	if !ext {
		t.Fatal("U-58: extended flag not set")
	}
	if _, ok2, _ := extendOrderDeadline(ctx, p, parseUUIDText(id), now); ok2 {
		t.Fatal("U-58: a second extension must be refused")
	}
	if again := read(id); again.Sub(after) > time.Millisecond || after.Sub(again) > time.Millisecond {
		t.Fatal("U-58: refused extension still moved the deadline")
	}
	// Overdue row: must land at least a week out, not in the past.
	oid := mk(now.AddDate(0, 0, -10))
	if _, ok3, err := extendOrderDeadline(ctx, p, parseUUIDText(oid), now); err != nil || !ok3 {
		t.Fatalf("U-58: overdue extension failed: %v", err)
	}
	if got := read(oid); got.Before(now.AddDate(0, 0, 7).Add(-time.Millisecond)) {
		t.Fatalf("U-58: overdue extension bought no time: %s", got)
	}
	// NULL deadline: extension establishes one.
	nid := mk(nil)
	if _, ok4, err := extendOrderDeadline(ctx, p, parseUUIDText(nid), now); err != nil || !ok4 {
		t.Fatalf("U-58: null-deadline extension failed: %v", err)
	}
	if got := read(nid); got.Before(now.AddDate(0, 0, 7).Add(-time.Millisecond)) {
		t.Fatalf("U-58: null deadline must yield now+7, got %s", got)
	}
}

// U-58: the handler must delegate, and the SQL must forbid a backwards move.
func TestFixme4U58ExtendSourcePins(t *testing.T) {
	b, err := os.ReadFile("order_actions.go")
	if err != nil {
		t.Skip("source not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "func (a *App) handleOrderExtend(")
	if i < 0 {
		t.Fatal("handleOrderExtend missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	body := s[i:]
	if j >= 0 {
		body = s[i : i+10+j]
	}
	if !strings.Contains(body, "extendOrderDeadline(r.Context(), pool, id, time.Now())") {
		t.Fatal("U-58: handler must delegate to extendOrderDeadline")
	}
	if strings.Contains(body, "AddDate(") {
		t.Fatal("U-58: handler re-implements the deadline inline")
	}
	if !strings.Contains(s, "AND (auto_release_at IS NULL OR $1 > auto_release_at)") {
		t.Fatal("U-58: SQL must refuse a backwards deadline move")
	}
}
