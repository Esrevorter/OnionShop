package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// U-48: rename must transition the actual row, keep the slug (URL identity)
// stable, leave sibling rows untouched, and reject unknown ids.
func TestFixme4U48CategoryRename(t *testing.T) {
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
	if _, err := p.Exec(ctx, `INSERT INTO public.categories (slug,name) VALUES ('u48-rename-a','U48 Alpha'),('u48-rename-b','U48 Beta')
		ON CONFLICT (slug) DO UPDATE SET name=EXCLUDED.name`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM public.categories WHERE slug LIKE 'u48-rename-%'`) }()
	var id int
	var slug string
	if err := p.QueryRow(ctx, `SELECT id, slug FROM public.categories WHERE slug='u48-rename-a'`).Scan(&id, &slug); err != nil {
		t.Fatal(err)
	}
	old, err := renameCategory(ctx, p, id, "U48 Alpha Renamed")
	if err != nil || old != "U48 Alpha" {
		t.Fatalf("U-48: rename must return the previous name: old=%q err=%v", old, err)
	}
	var name, slugAfter string
	if err := p.QueryRow(ctx, `SELECT name, slug FROM public.categories WHERE id=$1`, id).Scan(&name, &slugAfter); err != nil {
		t.Fatal(err)
	}
	if name != "U48 Alpha Renamed" {
		t.Fatalf("U-48: state change not applied: name=%q", name)
	}
	if slugAfter != slug {
		t.Fatalf("U-48: slug must not change on rename: %q -> %q", slug, slugAfter)
	}
	var beta string
	if err := p.QueryRow(ctx, `SELECT name FROM public.categories WHERE slug='u48-rename-b'`).Scan(&beta); err != nil || beta != "U48 Beta" {
		t.Fatalf("U-48: sibling row touched: %q %v", beta, err)
	}
	if _, err := renameCategory(ctx, p, 999999999, "Whatever"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("U-48: unknown id must be ErrNoRows, got %v", err)
	}
}

// U-48 mount proof: GET on the POST-only route must 405 (mounted). An unmounted
// path 303s an anonymous visitor to / via handleNotFound; CSRF fires before
// routing on POSTs, so GET is the probe that can actually distinguish.
func TestFixme4U48CategoryRenameMounted(t *testing.T) {
	a := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{})
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/categories/rename", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("U-48: /admin/categories/rename not mounted as POST-only (code=%d loc=%q)", rec.Code, rec.Header().Get("Location"))
	}
}
