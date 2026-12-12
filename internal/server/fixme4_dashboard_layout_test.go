package server

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// U-50: the dashboard must render inside one layout section (no stray rows
// outside it), carry five stat cards on an auto-fit grid, link the shipped
// order/dispute consoles instead of "Coming soon", and keep the Maintenance
// link out of the stat cards.
func TestFixme4U50DashboardStructure(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/page_admin_dashboard.html")
	if err != nil {
		t.Skip("dashboard template not reachable from test wd")
	}
	s := string(b)
	if strings.Contains(s, "Coming soon") {
		t.Fatal("U-50: shipped consoles must not be labeled Coming soon")
	}
	if strings.Contains(s, `<a class="stat-link" href="/admin/maintenance">Maintenance</a>`) {
		t.Fatal("U-50: stray Maintenance link inside a stat card")
	}
	if n := strings.Count(s, `class="stat-card"`); n != 5 {
		t.Fatalf("U-50: want 5 stat cards, got %d", n)
	}
	if !strings.Contains(s, "admin-grid admin-grid-stats") {
		t.Fatal("U-50: stat grid must use the auto-fit modifier")
	}
	end := strings.LastIndex(s, "</section>")
	if end < 0 {
		t.Fatal("U-50: no layout section")
	}
	tail := strings.TrimSpace(s[end+len("</section>"):])
	tail = strings.TrimSpace(strings.TrimSuffix(tail, "{{end}}"))
	if tail != "" {
		t.Fatalf("U-50: content renders outside </section>: %q", tail)
	}
	if !strings.Contains(s, `<a href="/admin/maintenance/preview" class="action-btn">`) {
		t.Fatal("U-50: preview must live in the action grid, not a stray row")
	}
	for _, h := range []string{"/admin/orders", "/admin/disputes"} {
		if !strings.Contains(s, `href="`+h+`"`) {
			t.Fatalf("U-50: shipped console %s must be linked from its stat card", h)
		}
	}
}

func TestFixme4U50DashboardCountsWired(t *testing.T) {
	b, err := os.ReadFile("admin_handlers.go")
	if err != nil {
		t.Skip("admin_handlers.go not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "func (a *App) handleAdminDashboard(")
	if i < 0 {
		t.Fatal("handleAdminDashboard missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	if j < 0 {
		t.Fatal("cannot bound handleAdminDashboard body")
	}
	body := s[i : i+10+j]
	if strings.Contains(body, "= 0, 0") {
		t.Fatal("U-50: dashboard counts hardcoded again")
	}
	if !strings.Contains(body, "dashboardCounts(ctx, pool)") {
		t.Fatal("U-50: handler must call dashboardCounts")
	}
}

// U-50: the counts must track real state. Flip one order's status and require
// the open-order count to move by exactly one; same for a resolved dispute
// reopened to NULL. No fixture-presence greens: an empty orders table fails.
func TestFixme4U50DashboardCountsLive(t *testing.T) {
	// U-51: both deltas are unconditional and side-effect-free. A fixture order
	// and dispute are created inside a transaction that ALWAYS rolls back, so no
	// real rehearsal row is mutated and no resolved-dispute fixture is required.
	// The resolution vocabulary is read from the live CHECK constraint, never
	// invented. An empty orders table fails loudly (FK values are borrowed from
	// an existing order).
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
	var cust, vend string
	if err := p.QueryRow(ctx, `SELECT customer_id::text, vendor_id::text FROM public.orders LIMIT 1`).Scan(&cust, &vend); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("U-51: money_test has no orders to borrow FK values from — the delta proof needs the rehearsal fixture")
		}
		t.Fatal(err)
	}
	var condef string
	if err := p.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid='public.disputes'::regclass AND conname='disputes_resolution_check'`).Scan(&condef); err != nil {
		t.Fatalf("U-51: cannot read resolution CHECK: %v", err)
	}
	m := regexp.MustCompile(`ARRAY\[([^\]]*)\]`).FindStringSubmatch(condef)
	if m == nil {
		t.Fatalf("U-51: resolution CHECK is not an ARRAY literal: %s", condef)
	}
	allowed := map[string]bool{}
	for _, v := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(m[1], -1) {
		allowed[v[1]] = true
	}
	if !allowed["refunded"] {
		t.Fatalf("U-51: resolution vocabulary changed (no 'refunded'): %v", allowed)
	}
	beforeO, beforeD := dashboardCounts(ctx, p)
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var oid string
	if err := tx.QueryRow(ctx, `INSERT INTO public.orders (checkout_ref, customer_id, vendor_id, status, total_usd_cents)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'awaiting_payment', 1) RETURNING id::text`, cust, vend).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	var did string
	if err := tx.QueryRow(ctx, `INSERT INTO public.disputes (order_id, opened_by, reason)
		VALUES ($1::uuid, $2::uuid, 'U-51 fixture dispute for the dashboard count delta proof') RETURNING id::text`, oid, cust).Scan(&did); err != nil {
		t.Fatal(err)
	}
	o, d := dashboardCounts(ctx, tx)
	if o != beforeO+1 || d != beforeD+1 {
		t.Fatalf("U-51: fixture insert not counted: orders %d->%d (want +1), disputes %d->%d (want +1)", beforeO, o, beforeD, d)
	}
	for _, st := range []string{"in_escrow", "shipped"} {
		if _, err := tx.Exec(ctx, `UPDATE public.orders SET status=$1 WHERE id=$2::uuid`, st, oid); err != nil {
			t.Fatal(err)
		}
		if o, _ := dashboardCounts(ctx, tx); o != beforeO+1 {
			t.Fatalf("U-51: %s must still count as open: got %d want %d", st, o, beforeO+1)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE public.orders SET status='released' WHERE id=$1::uuid`, oid); err != nil {
		t.Fatal(err)
	}
	if o, _ := dashboardCounts(ctx, tx); o != beforeO {
		t.Fatalf("U-51: released order must drop from open count: got %d want %d", o, beforeO)
	}
	if _, err := tx.Exec(ctx, `UPDATE public.disputes SET resolution='refunded', resolved_at=now() WHERE id=$1::uuid`, did); err != nil {
		t.Fatal(err)
	}
	if _, d := dashboardCounts(ctx, tx); d != beforeD {
		t.Fatalf("U-51: resolved dispute must drop from open count: got %d want %d", d, beforeD)
	}
	if _, err := tx.Exec(ctx, `UPDATE public.disputes SET resolution=NULL, resolved_at=NULL WHERE id=$1::uuid`, did); err != nil {
		t.Fatal(err)
	}
	if _, d := dashboardCounts(ctx, tx); d != beforeD+1 {
		t.Fatalf("U-51: reopened dispute must count again: got %d want %d", d, beforeD+1)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM public.orders WHERE id=$1::uuid`, oid).Scan(&n); err != nil || n != 0 {
		t.Fatalf("U-51: fixture order leaked after rollback: n=%d err=%v", n, err)
	}
	if err := p.QueryRow(ctx, `SELECT count(*) FROM public.disputes WHERE id=$1::uuid`, did).Scan(&n); err != nil || n != 0 {
		t.Fatalf("U-51: fixture dispute leaked after rollback: n=%d err=%v", n, err)
	}
	afterO, afterD := dashboardCounts(ctx, p)
	if afterO != beforeO || afterD != beforeD {
		t.Fatalf("U-51: counts not restored after rollback: orders %d->%d, disputes %d->%d", beforeO, afterO, beforeD, afterD)
	}
}
