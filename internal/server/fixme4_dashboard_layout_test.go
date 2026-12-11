package server

import (
	"context"
	"errors"
	"os"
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
	var total int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM public.orders`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Fatal("U-50: money_test has no orders — the delta proof needs the rehearsal fixture")
	}
	beforeO, beforeD := dashboardCounts(ctx, p)
	var id, st string
	if err := p.QueryRow(ctx, `SELECT id, status FROM public.orders
		ORDER BY (status IN ('awaiting_payment','in_escrow','shipped')) ASC LIMIT 1`).Scan(&id, &st); err != nil {
		t.Fatal(err)
	}
	isOpen := st == "awaiting_payment" || st == "in_escrow" || st == "shipped"
	target, want := "in_escrow", beforeO+1
	if isOpen {
		target, want = "released", beforeO-1
	}
	if _, err := p.Exec(ctx, `UPDATE public.orders SET status=$1 WHERE id=$2`, target, id); err != nil {
		t.Fatal(err)
	}
	defer p.Exec(ctx, `UPDATE public.orders SET status=$1 WHERE id=$2`, st, id)
	afterO, _ := dashboardCounts(ctx, p)
	if afterO != want {
		t.Fatalf("U-50: open-order count did not track the state change: before=%d after=%d want=%d", beforeO, afterO, want)
	}
	var dSQL int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM public.disputes WHERE resolution IS NULL`).Scan(&dSQL); err != nil {
		t.Fatal(err)
	}
	if beforeD != dSQL {
		t.Fatalf("U-50: dispute count disagrees with the resolution-IS-NULL predicate: %d vs %d", beforeD, dSQL)
	}
	var did, res string
	err = p.QueryRow(ctx, `SELECT id, resolution FROM public.disputes WHERE resolution IS NOT NULL LIMIT 1`).Scan(&did, &res)
	if err == nil {
		if _, err := p.Exec(ctx, `UPDATE public.disputes SET resolution=NULL WHERE id=$1`, did); err != nil {
			t.Fatal(err)
		}
		defer p.Exec(ctx, `UPDATE public.disputes SET resolution=$1 WHERE id=$2`, res, did)
		_, afterD := dashboardCounts(ctx, p)
		if afterD != dSQL+1 {
			t.Fatalf("U-50: reopened dispute not counted: before=%d after=%d", dSQL, afterD)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}
