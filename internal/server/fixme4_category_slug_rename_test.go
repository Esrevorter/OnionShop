package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// U-49: slug rename transitions the URL identity, keeps the display name and
// sibling rows stable, rejects unknown ids, and a UNIQUE collision mutates
// nothing.
func TestFixme4U49CategorySlugRename(t *testing.T) {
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
	if _, err := p.Exec(ctx, `INSERT INTO public.categories (slug,name) VALUES ('u49-a','U49 A'),('u49-b','U49 B')
		ON CONFLICT (slug) DO UPDATE SET name=EXCLUDED.name`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM public.categories WHERE slug LIKE 'u49-%'`) }()
	var id int
	var name string
	if err := p.QueryRow(ctx, `SELECT id, name FROM public.categories WHERE slug='u49-a'`).Scan(&id, &name); err != nil {
		t.Fatal(err)
	}
	old, err := renameCategorySlug(ctx, p, id, "u49-a-renamed")
	if err != nil || old != "u49-a" {
		t.Fatalf("U-49: must return previous slug: old=%q err=%v", old, err)
	}
	var slug, nameAfter string
	if err := p.QueryRow(ctx, `SELECT slug, name FROM public.categories WHERE id=$1`, id).Scan(&slug, &nameAfter); err != nil {
		t.Fatal(err)
	}
	if slug != "u49-a-renamed" {
		t.Fatalf("U-49: slug not changed: %q", slug)
	}
	if nameAfter != name {
		t.Fatalf("U-49: name must be stable: %q -> %q", name, nameAfter)
	}
	var b string
	if err := p.QueryRow(ctx, `SELECT slug FROM public.categories WHERE name='U49 B'`).Scan(&b); err != nil || b != "u49-b" {
		t.Fatalf("U-49: sibling touched: %q %v", b, err)
	}
	if _, err := renameCategorySlug(ctx, p, id, "u49-b"); err == nil {
		t.Fatal("U-49: collision must error")
	}
	var aSlug, bSlug string
	_ = p.QueryRow(ctx, `SELECT slug FROM public.categories WHERE id=$1`, id).Scan(&aSlug)
	_ = p.QueryRow(ctx, `SELECT slug FROM public.categories WHERE name='U49 B'`).Scan(&bSlug)
	if aSlug != "u49-a-renamed" || bSlug != "u49-b" {
		t.Fatalf("U-49: collision mutated rows: a=%q b=%q", aSlug, bSlug)
	}
	if _, err := renameCategorySlug(ctx, p, 999999999, "u49-x"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("U-49: unknown id must be ErrNoRows, got %v", err)
	}
}

func TestFixme4U49ValidateCategorySlug(t *testing.T) {
	for _, s := range []string{"ab", "electronics", "a-1", "cat-2-sub"} {
		if err := validateCategorySlug(s); err != nil {
			t.Fatalf("U-49: valid %q rejected: %v", s, err)
		}
	}
	for _, s := range []string{"", "a", "AB", "has space", "under_score", "slash/x", strings.Repeat("a", 51)} {
		if err := validateCategorySlug(s); err == nil {
			t.Fatalf("U-49: invalid %q accepted", s)
		}
	}
}

func TestFixme4U49CategorySlugRenameMounted(t *testing.T) {
	a := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{})
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/categories/rename-slug", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("U-49: /admin/categories/rename-slug not mounted POST-only (code=%d loc=%q)", rec.Code, rec.Header().Get("Location"))
	}
}
