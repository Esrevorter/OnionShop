package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (a *App) adminPool() (*pgxpool.Pool, bool) {
	p, ok := a.deps.Pool.(*pgxpool.Pool)
	return p, ok
}

type AdminDashboardData struct {
	AuthData
	WithdrawalsHeld int64
	UserCount       int64
	VendorCount     int64
	PendingVendors  int64
	OrderCount      int64
	DisputeCount    int64
}

type AdminUserData struct {
	ID        string
	Username  string
	Role      string
	Status    string
	CreatedAt time.Time
}

type adminUserListData struct {
	AuthData
	Users []AdminUserData
}

type AdminCategory struct {
	ID   int64
	Slug string
	Name string
}

type CategoryData struct {
	AuthData
	Categories []AdminCategory
}

func (a *App) handleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		log.Printf("server: admin dashboard failed: database pool is not *pgxpool.Pool (type: %T)", a.deps.Pool)
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	data := &AdminDashboardData{AuthData: a.baseData(r)}

	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.users`).Scan(&data.UserCount); err != nil {
		log.Printf("server: admin user count failed: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.vendors`).Scan(&data.VendorCount); err != nil {
		log.Printf("server: admin vendor count failed: %v", err)
	}
	if a.auth != nil {
		if pending, err := a.auth.VendorListPending(ctx); err == nil {
			data.PendingVendors = int64(len(pending))
		}
	}
	data.OrderCount, data.DisputeCount = dashboardCounts(ctx, pool)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.withdrawals WHERE velocity_hold_at IS NOT NULL AND velocity_acked_at IS NULL`).Scan(&data.WithdrawalsHeld); err != nil {
		log.Printf("server: admin held withdrawal count failed: %v", err)
	}

	a.renderAs(w, "admin_dashboard", http.StatusOK, data)
}

func (a *App) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		log.Printf("server: admin users failed: database pool is not *pgxpool.Pool")
		writeGenericError(w)
		return
	}
	data := adminUserListData{AuthData: a.baseData(r)}
	users, err := fetchAdminUsers(r.Context(), pool)
	if err != nil {
		log.Printf("server: admin user list failed: %v", err)
		data.Error = "could not load users"
		a.renderAs(w, "admin_users", http.StatusInternalServerError, data)
		return
	}
	data.Users = users
	if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
		return
	}
	a.renderAs(w, "admin_users", http.StatusOK, data)
}

func (a *App) handleAdminBanUser(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		log.Printf("server: admin ban failed: database pool is not *pgxpool.Pool")
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()

	targetID := strings.TrimSpace(r.FormValue("user_id"))
	action := r.FormValue("action")
	if targetID == "" || (action != "ban" && action != "unban") {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	uid := parseUUIDText(targetID)
	if !uid.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	newStatus := "active"
	if action == "ban" {
		newStatus = "banned"
	}
	if _, err := pool.Exec(ctx, `UPDATE public.users SET status = $1, updated_at = now() WHERE id = $2`, newStatus, uid); err != nil {
		log.Printf("server: admin ban write failed: %v", err)
		writeGenericError(w)
		return
	}

	if action == "ban" {
		// T-06: retry once; baseData re-checks status live so stale sessions stay fail-closed.
		var kerr error
		for attempt := 0; attempt < 2; attempt++ {
			if kerr = a.InvalidateUserSessions(ctx, targetID); kerr == nil {
				break
			}
		}
		if kerr != nil {
			alertf("high", "ops", "admin ban session kill failed for %s (live status check still denies): %v", targetID, kerr)
		}
	}

	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func fetchAdminUsers(ctx context.Context, pool *pgxpool.Pool) ([]AdminUserData, error) {
	rows, err := pool.Query(ctx, `SELECT id, username, role, status, created_at FROM public.users ORDER BY created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminUserData{}
	for rows.Next() {
		var (
			raw pgtype.UUID
			u   AdminUserData
		)
		if err := rows.Scan(&raw, &u.Username, &u.Role, &u.Status, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.ID = uuidString(raw)
		out = append(out, u)
	}
	return out, rows.Err()
}

func (a *App) handleAdminCategories(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	data := a.baseData(r)

	rows, err := pool.Query(ctx, `SELECT id, slug, name FROM public.categories ORDER BY id ASC`)
	if err != nil {
		log.Printf("server: admin category list failed: %v", err)
		data.Error = "could not load categories"
		a.renderAs(w, "admin_categories", http.StatusInternalServerError, CategoryData{AuthData: data})
		return
	}
	defer rows.Close()

	var categories []AdminCategory
	for rows.Next() {
		var c AdminCategory
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name); err != nil {
			log.Printf("server: admin category scan failed: %v", err)
			continue
		}
		categories = append(categories, c)
	}

	a.renderAs(w, "admin_categories", http.StatusOK, CategoryData{AuthData: data, Categories: categories})
}

func (a *App) handleAdminCategoryCreate(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)

	fail := func(msg string) {
		data.Error = msg
		if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
			return
		}
		rows, err := pool.Query(ctx, `SELECT id, slug, name FROM public.categories ORDER BY id ASC`)
		if err == nil {
			defer rows.Close()
			var categories []AdminCategory
			for rows.Next() {
				var c AdminCategory
				if err := rows.Scan(&c.ID, &c.Slug, &c.Name); err == nil {
					categories = append(categories, c)
				}
			}
			a.renderAs(w, "admin_categories", http.StatusUnprocessableEntity, CategoryData{AuthData: data, Categories: categories})
			return
		}
		a.renderAs(w, "admin_categories", http.StatusUnprocessableEntity, CategoryData{AuthData: data})
	}

	name := strings.TrimSpace(r.FormValue("name"))
	slug := strings.ToLower(strings.TrimSpace(r.FormValue("slug")))

	if len(name) < 2 || len(name) > 50 {
		fail("Category name must be 2-50 characters.")
		return
	}
	if err := validateCategorySlug(slug); err != nil {
		fail(categorySlugError(err))
		return
	}

	_, err := pool.Exec(ctx, `INSERT INTO public.categories (slug, name) VALUES ($1, $2)`, slug, name)
	if err != nil {
		log.Printf("server: admin category create failed: %v", err)
		fail("Could not create category. Slug may already exist.")
		return
	}

	data.Flash = "Category created successfully."
	http.Redirect(w, r, "/admin/categories", http.StatusSeeOther)
}

func generateTempPassword() string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 16)
	for i := range b {
		num, _ := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		b[i] = charset[num.Int64()]
	}
	return string(b)
}

func (a *App) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)

	userIDStr := chi.URLParam(r, "id")
	uid := parseUUIDText(userIDStr)
	if !uid.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	tempPass := generateTempPassword()
	hash, _, err := HashPassword(tempPass)
	if err != nil {
		log.Printf("server: password hash failed: %v", err)
		writeGenericError(w)
		return
	}

	_, err = pool.Exec(ctx, `UPDATE public.users SET password_hash = $1, updated_at = now() WHERE id = $2`, hash, uid)
	if err != nil {
		log.Printf("server: password reset update failed: %v", err)
		writeGenericError(w)
		return
	}

	if err := a.InvalidateUserSessions(ctx, uuidString(uid)); err != nil {
		log.Printf("server: session invalidation after password reset failed (non-fatal): %v", err)
	}

	data.Flash = fmt.Sprintf("Password reset successful. Temporary password: %s (Provide this to the user securely)", tempPass)

	users, err := fetchAdminUsers(ctx, pool)
	if err == nil {
		a.renderAs(w, "admin_users", http.StatusOK, adminUserListData{AuthData: data, Users: users})
	} else {
		http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
	}
}

func (a *App) registerAdminRoutes(r chi.Router) {
	a.registerOverpayRoutes(r)
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin", a.handleAdminDashboard)
	r.With(admin).Get("/admin/users", a.handleAdminUsers)
	r.With(admin).Post("/admin/users/ban", a.handleAdminBanUser)
	r.With(admin).Post("/admin/users/{id}/reset-password", a.handleAdminResetPassword)
	r.With(admin).Get("/admin/categories", a.handleAdminCategories)
	r.With(admin).Post("/admin/categories", a.handleAdminCategoryCreate)
	r.With(admin).Post("/admin/categories/rename", a.handleAdminCategoryRename)
	r.With(admin).Post("/admin/categories/rename-slug", a.handleAdminCategoryRenameSlug)
}

// renameCategory applies a display-name change and returns the previous name
// for the audit trail. The slug is the URL identity and is deliberately not
// touched, so existing /category/{slug} links keep working.
func renameCategory(ctx context.Context, pool *pgxpool.Pool, id int, name string) (string, error) {
	var old string
	if err := pool.QueryRow(ctx, `SELECT name FROM public.categories WHERE id=$1`, id).Scan(&old); err != nil {
		return "", err
	}
	tag, err := pool.Exec(ctx, `UPDATE public.categories SET name=$1 WHERE id=$2`, name, id)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", pgx.ErrNoRows
	}
	return old, nil
}

// handleAdminCategoryRename mirrors the create handler's validation and
// fail-render pattern, adds the honeypot check used by other admin POSTs, and
// audits the old->new transition (details is jsonb, so json-marshalled).
func (a *App) handleAdminCategoryRename(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/categories", http.StatusSeeOther)
		return
	}
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	data := a.baseData(r)
	fail := func(msg string) {
		data.Error = msg
		if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
			return
		}
		rows, err := pool.Query(ctx, `SELECT id, slug, name FROM public.categories ORDER BY id ASC`)
		if err == nil {
			defer rows.Close()
			var categories []AdminCategory
			for rows.Next() {
				var c AdminCategory
				if rows.Scan(&c.ID, &c.Slug, &c.Name) == nil {
					categories = append(categories, c)
				}
			}
			a.renderAs(w, "admin_categories", http.StatusUnprocessableEntity, CategoryData{AuthData: data, Categories: categories})
			return
		}
		a.renderAs(w, "admin_categories", http.StatusUnprocessableEntity, CategoryData{AuthData: data})
	}
	id, err := strconv.Atoi(strings.TrimSpace(r.FormValue("id")))
	if err != nil || id <= 0 {
		fail("Invalid category.")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if len(name) < 2 || len(name) > 50 {
		fail("Category name must be 2-50 characters.")
		return
	}
	old, err := renameCategory(ctx, pool, id, name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			fail("Category not found.")
			return
		}
		log.Printf("server: admin category rename failed: %v", err)
		fail("Could not rename category.")
		return
	}
	if a.auth != nil {
		details, _ := json.Marshal(map[string]string{"old": old, "new": name})
		_ = a.auth.AuditAppend(ctx, *uid, "user", "category.rename", "categories:"+strconv.Itoa(id), string(details))
	}
	data.Flash = "Category renamed."
	http.Redirect(w, r, "/admin/categories", http.StatusSeeOther)
}

// validateCategorySlug is the single source of slug rules for create AND
// rename (2-50 chars, lowercase letters/digits/hyphens). Messages are preserved
// verbatim from the original create handler so its rendered output is unchanged.
// U-74: ST1005 requires Go-convention error strings (lowercase, no trailing
// punctuation), but these two errors are shown verbatim to admins. The validator
// returns sentinels; categorySlugError restores the sentence-case UI copy, so the
// user-visible text is byte-identical to what it was before U-74.
var (
	errSlugLength  = errors.New("slug must be 2-50 characters")
	errSlugCharset = errors.New("slug may contain only lowercase letters, numbers, and hyphens")
)

func validateCategorySlug(slug string) error {
	if len(slug) < 2 || len(slug) > 50 {
		return errSlugLength
	}
	for _, c := range slug {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return errSlugCharset
		}
	}
	return nil
}

// categorySlugError maps validator errors to the admin UI copy. Unknown errors
// pass through verbatim, exactly as fail(err.Error()) did before.
func categorySlugError(err error) string {
	switch {
	case errors.Is(err, errSlugLength):
		return "Category slug must be 2-50 characters."
	case errors.Is(err, errSlugCharset):
		return "Slug can only contain lowercase letters, numbers, and hyphens."
	default:
		return err.Error()
	}
}

// renameCategorySlug changes the URL identity and returns the previous slug for
// the audit trail. The DB UNIQUE constraint is the real collision guard; the
// SELECT only fetches the old value. Products reference categories by id, so
// listings stay attached across a slug change.
func renameCategorySlug(ctx context.Context, pool *pgxpool.Pool, id int, slug string) (string, error) {
	var old string
	if err := pool.QueryRow(ctx, `SELECT slug FROM public.categories WHERE id=$1`, id).Scan(&old); err != nil {
		return "", err
	}
	tag, err := pool.Exec(ctx, `UPDATE public.categories SET slug=$1 WHERE id=$2`, slug, id)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", pgx.ErrNoRows
	}
	return old, nil
}

func (a *App) handleAdminCategoryRenameSlug(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/categories", http.StatusSeeOther)
		return
	}
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		writeGenericError(w)
		return
	}
	data := a.baseData(r)
	fail := func(msg string) {
		data.Error = msg
		if data.Captcha = a.newChallenge(w, r, "admin"); data.Captcha == nil {
			return
		}
		rows, err := pool.Query(ctx, `SELECT id, slug, name FROM public.categories ORDER BY id ASC`)
		if err == nil {
			defer rows.Close()
			var categories []AdminCategory
			for rows.Next() {
				var c AdminCategory
				if rows.Scan(&c.ID, &c.Slug, &c.Name) == nil {
					categories = append(categories, c)
				}
			}
			a.renderAs(w, "admin_categories", http.StatusUnprocessableEntity, CategoryData{AuthData: data, Categories: categories})
			return
		}
		a.renderAs(w, "admin_categories", http.StatusUnprocessableEntity, CategoryData{AuthData: data})
	}
	id, err := strconv.Atoi(strings.TrimSpace(r.FormValue("id")))
	if err != nil || id <= 0 {
		fail("Invalid category.")
		return
	}
	slug := strings.ToLower(strings.TrimSpace(r.FormValue("slug")))
	if err := validateCategorySlug(slug); err != nil {
		fail(categorySlugError(err))
		return
	}
	old, err := renameCategorySlug(ctx, pool, id, slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			fail("Category not found.")
			return
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			fail("That slug is already used by another category.")
			return
		}
		log.Printf("server: admin category slug rename failed: %v", err)
		fail("Could not rename slug.")
		return
	}
	if a.auth != nil {
		details, _ := json.Marshal(map[string]string{"old": old, "new": slug})
		_ = a.auth.AuditAppend(ctx, *uid, "user", "category.rename_slug", "categories:"+strconv.Itoa(id), string(details))
	}
	data.Flash = "Category slug renamed. Links to the old slug no longer resolve."
	http.Redirect(w, r, "/admin/categories", http.StatusSeeOther)
}

// dashboardQuerier is the read surface dashboardCounts needs. *pgxpool.Pool
// and pgx.Tx both satisfy it: production reads the pool; the delta regression
// reads its own transaction, because Read Committed hides uncommitted fixture
// rows from every other connection (pool reads made the assertions vacuous).
type dashboardQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// dashboardCounts reports live workload: orders still needing attention
// (awaiting payment, in escrow, shipped) and unresolved disputes — the same
// resolution-IS-NULL predicate the dispute console and nav badge use. Fail-soft
// like the sibling counts: a failed query logs and leaves zero.
func dashboardCounts(ctx context.Context, q dashboardQuerier) (int64, int64) {
	var orders, disputes int64
	if err := q.QueryRow(ctx, `SELECT count(*) FROM public.orders WHERE status IN ('awaiting_payment','in_escrow','shipped')`).Scan(&orders); err != nil {
		log.Printf("server: admin open order count failed: %v", err)
	}
	if err := q.QueryRow(ctx, `SELECT count(*) FROM public.disputes WHERE resolution IS NULL`).Scan(&disputes); err != nil {
		log.Printf("server: admin open dispute count failed: %v", err)
	}
	return orders, disputes
}
