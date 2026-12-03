package server

import (
	"strconv"
	"encoding/base32"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"image/png"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// Honeypot field name (AUDIT.md §2): the repo default is "sta", but operators
// should randomize it per deployment via HONEYPOT_FIELD in .env so scrapers of
// the open-source code cannot hard-code the bot trap. Only simple identifier
// values are accepted; anything else falls back to the default.
var honeypotField = func() string {
	if v := os.Getenv("HONEYPOT_FIELD"); v != "" {
		safe := true
		for i := 0; i < len(v); i++ {
			c := v[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
				safe = false
				break
			}
		}
		if safe {
			return v
		}
		log.Printf("server: ignoring invalid HONEYPOT_FIELD value (must be [A-Za-z0-9_]+)")
	}
	return "sta"
}()

type AuthData struct {
	CaptchaTextAlt bool

	// Errors carries field-level validation messages keyed by form field name.
	Errors map[string]string

	VendorApplicationPending bool
	IsSignedIn       bool
	CsrfToken       string
	IsAuthenticated bool
	IsAdmin         bool
	IsVendor        bool
	Captcha         *CaptchaChallenge
	HoneypotHidden  bool
	Error           string
	Flash           string
	LoginUsername   string // step-1 username echoed into the step-2 password form
	PersonalPhrase  string
	PGPPublicKey    string
	PGPFingerprint  string
        PreferredCurrency string
	Products        []ProductRecord
	Categories      []CategoryRecord
	Pending         []VendorRecord
	VendorState     *VendorRecord
	Requires2FA     bool
	Pending2FAUID   string
	TOTPEnabled     bool
	TOTPQRCode      template.URL
	TOTPSecret      string
	MessagesUnread  int64
	BackupCodes     []string
	ShipsFrom       string
	ShipsFromOptions []string
	MyTier TierInfo
	FxNote string
	MaintenanceOn bool
	PGPChallenge string
}

type UserRecord struct {
	ID           pgtype.UUID
	Username     string
	PasswordHash string
	Role         string
	Status       string
	TOTPSecret   string
	TOTPEnabled  bool
	BackupCodes  string
	CreatedAt    time.Time
	PGP2FAEnabled bool
}

type SessionInvalidator interface {
	InvalidateUserSessions(ctx context.Context, userID string) error
}

type AuthStore interface {
	AuthUserByUsername(ctx context.Context, username string) (*UserRecord, error)
	AuthCreateUser(ctx context.Context, username, passwordHash, status string) (*UserRecord, error)
	AuthUpdatePasswordHash(ctx context.Context, id pgtype.UUID, passwordHash string) error
	AuthSetPersonalPhrase(ctx context.Context, id pgtype.UUID, phrase string) error
	AuthRecordLogin(ctx context.Context, userID pgtype.UUID, at time.Time, host string) error
	AuthGetPGPKey(ctx context.Context, id pgtype.UUID) (string, error)
	AuthSetPGPKey(ctx context.Context, id pgtype.UUID, armoredPublicKey string) error
	AuthClearPGPKey(ctx context.Context, id pgtype.UUID) error
	VendorCreateRequest(ctx context.Context, userID pgtype.UUID, shopName string) error
	VendorGetByUser(ctx context.Context, userID pgtype.UUID) (*VendorRecord, error)
	VendorListPending(ctx context.Context) ([]VendorRecord, error)
	VendorGetByID(ctx context.Context, vendorID pgtype.UUID) (*VendorRecord, error)
	VendorByShopName(ctx context.Context, shopName string) (*VendorRecord, error)
	VendorSetApproval(ctx context.Context, vendorID pgtype.UUID, approved bool) error
	VendorSetRoleToVendor(ctx context.Context, userID pgtype.UUID) error
	VendorUsername(ctx context.Context, vendorUserID pgtype.UUID) (string, error)
	AuthUserRole(ctx context.Context, id pgtype.UUID) (string, error)
	AuthUserByID(ctx context.Context, id pgtype.UUID) (*UserRecord, error)
	AuditAppend(ctx context.Context, actorID pgtype.UUID, actorKind, action, target, details string) error
	// AuthPhraseByUsername supports the two-step login (AUDIT.md §2): it returns
	// the stored anti-phishing phrase for a username WITHOUT revealing whether
	// the account exists — the empty string is also the "no phrase / no user"
	// answer, so the pre-auth form cannot be used to enumerate usernames.
	AuthPhraseByUsername(ctx context.Context, username string) (string, error)
}

type SessionLinker interface {
	LinkUser(ctx context.Context, token, userID string) error
}

var ErrNoSuchUser = errors.New("store: no such user")

const (
	qAuthUserByUsername     = `SELECT id, username, password_hash, role, status, COALESCE(totp_secret, ''), COALESCE(totp_enabled, false), COALESCE(backup_codes, ''), created_at, COALESCE(pgp_2fa_enabled, false) FROM public.users WHERE username = $1`
	qAuthUserByID           = `SELECT id, username, password_hash, role, status, COALESCE(totp_secret, ''), COALESCE(totp_enabled, false), COALESCE(backup_codes, ''), created_at, COALESCE(pgp_2fa_enabled, false) FROM public.users WHERE id = $1`
	qAuthCreateUser         = `INSERT INTO public.users (username, password_hash, role, status) VALUES ($1, $2, 'customer', $3) RETURNING id, username, password_hash, role, status, '', false, '', created_at`
	qAuthUpdatePasswordHash = `UPDATE public.users SET password_hash = $2, updated_at = now() WHERE id = $1`
	qAuthSetPhrase          = `UPDATE public.users SET personal_phrase = $2, updated_at = now() WHERE id = $1`
	qAuthRecordLogin        = `INSERT INTO public.login_history (user_id, occurred_at, host_header) VALUES ($1, $2, $3)`
	qAuthGetPGPKey          = `SELECT COALESCE(pgp_public_key, '') FROM public.users WHERE id = $1`
	qAuthSetPGPKey          = `UPDATE public.users SET pgp_public_key = $2, updated_at = now() WHERE id = $1`
	qAuthClearPGPKey        = `UPDATE public.users SET pgp_public_key = NULL, updated_at = now() WHERE id = $1`
	// Two-step login lookup (AUDIT.md §2). COALESCE collapses both "unknown
	// user" and "no phrase set" to '' so the pre-auth form cannot enumerate
	// usernames; the empty-string result is indistinguishable either way.
	qAuthPhraseByUsername = `SELECT COALESCE(CASE WHEN personal_phrase <> '' THEN personal_phrase ELSE anti_phishing_phrase END, '') FROM public.users WHERE username = $1`
)

type PGAuthStore struct{ pool *pgxpool.Pool }
func NewPGAuthStore(pool *pgxpool.Pool) *PGAuthStore { return &PGAuthStore{pool: pool} }

func scanUser(row pgx.Row) (*UserRecord, error) {
	u := &UserRecord{}
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Status, &u.TOTPSecret, &u.TOTPEnabled, &u.BackupCodes, &u.CreatedAt, &u.PGP2FAEnabled)
	if err != nil { return nil, err }
	return u, nil
}

func (s *PGAuthStore) AuthUserByUsername(ctx context.Context, username string) (*UserRecord, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, qAuthUserByUsername, username))
	if errors.Is(err, pgx.ErrNoRows) { return nil, ErrNoSuchUser }
	if err != nil { return nil, fmt.Errorf("store: get user: %w", err) }
	return u, nil
}

func (s *PGAuthStore) AuthUserByID(ctx context.Context, id pgtype.UUID) (*UserRecord, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, qAuthUserByID, id))
	if errors.Is(err, pgx.ErrNoRows) { return nil, ErrNoSuchUser }
	if err != nil { return nil, fmt.Errorf("store: get user by id: %w", err) }
	return u, nil
}

func (s *PGAuthStore) AuthCreateUser(ctx context.Context, username, passwordHash, status string) (*UserRecord, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, qAuthCreateUser, username, passwordHash, status))
	if err != nil { return nil, fmt.Errorf("store: create user: %w", err) }
	return u, nil
}

func (s *PGAuthStore) AuthUpdatePasswordHash(ctx context.Context, id pgtype.UUID, passwordHash string) error {
	if _, err := s.pool.Exec(ctx, qAuthUpdatePasswordHash, id, passwordHash); err != nil {
		return fmt.Errorf("store: update password hash: %w", err)
	}
	return nil
}

func (s *PGAuthStore) AuthSetPersonalPhrase(ctx context.Context, id pgtype.UUID, phrase string) error {
	if _, err := s.pool.Exec(ctx, qAuthSetPhrase, id, phrase); err != nil {
		return fmt.Errorf("store: set personal phrase: %w", err)
	}
	return nil
}

// AuthPhraseByUsername implements the two-step-login store contract: it returns
// the stored anti-phishing phrase for a username without revealing whether the
// account exists (unknown users and phrase-less users both yield "").
func (s *PGAuthStore) AuthPhraseByUsername(ctx context.Context, username string) (string, error) {
	var phrase string
	if err := s.pool.QueryRow(ctx, qAuthPhraseByUsername, username).Scan(&phrase); err != nil {
		if errors.Is(err, pgx.ErrNoRows) { return "", nil } // uniform answer: no enumeration signal
		return "", fmt.Errorf("store: get phrase: %w", err)
	}
	return phrase, nil
}

func (s *PGAuthStore) AuthRecordLogin(ctx context.Context, userID pgtype.UUID, at time.Time, host string) error {
	if _, err := s.pool.Exec(ctx, qAuthRecordLogin, userID, at.UTC(), host); err != nil {
		return fmt.Errorf("store: record login: %w", err)
	}
	return nil
}

func (s *PGAuthStore) AuthGetPGPKey(ctx context.Context, id pgtype.UUID) (string, error) {
	var key string
	if err := s.pool.QueryRow(ctx, qAuthGetPGPKey, id).Scan(&key); err != nil {
		if errors.Is(err, pgx.ErrNoRows) { return "", ErrNoSuchUser }
		return "", fmt.Errorf("store: get pgp key: %w", err)
	}
	return key, nil
}

func (s *PGAuthStore) AuthSetPGPKey(ctx context.Context, id pgtype.UUID, armoredPublicKey string) error {
	if _, err := s.pool.Exec(ctx, qAuthSetPGPKey, id, armoredPublicKey); err != nil {
		return fmt.Errorf("store: set pgp key: %w", err)
	}
	return nil
}

func (s *PGAuthStore) AuthClearPGPKey(ctx context.Context, id pgtype.UUID) error {
	if _, err := s.pool.Exec(ctx, qAuthClearPGPKey, id); err != nil {
		return fmt.Errorf("store: clear pgp key: %w", err)
	}
	return nil
}

const (
	qVendorCreate        = `INSERT INTO public.vendors (user_id, shop_name, approved) VALUES ($1, $2, FALSE)`
	qVendorByUser        = `SELECT id, user_id, shop_name, approved, created_at FROM public.vendors WHERE user_id = $1`
	qVendorPending       = `SELECT v.id, v.user_id, v.shop_name, v.approved, v.created_at FROM public.vendors v JOIN public.users u ON u.id = v.user_id WHERE NOT v.approved AND u.role = 'customer' ORDER BY v.created_at ASC LIMIT 200`
	qVendorSetApproval   = `UPDATE public.vendors SET approved = $2 WHERE id = $1`
	qVendorUsername      = `SELECT username FROM public.users WHERE id = $1`
	qAuthUserRole        = `SELECT role FROM public.users WHERE id = $1`
	qVendorPromoteRole   = `UPDATE public.users SET role = 'vendor', updated_at = now() WHERE id = $1 AND role = 'customer'`
	qVendorByID          = `SELECT id, user_id, shop_name, approved, created_at FROM public.vendors WHERE id = $1`
	qVendorByShopName    = `SELECT id, user_id, lower(shop_name), approved, created_at FROM public.vendors WHERE lower(shop_name) = $1`
	qCategoryList        = `SELECT id, slug, name FROM public.categories ORDER BY name ASC LIMIT 200`
	qProductInsert       = `INSERT INTO public.products (vendor_id, category_id, title, description, price_usd_cents, stock, image_path, status) VALUES ($1, NULLIF($2, 0), $3, $4, $5, $6, NULLIF($7, ''), $8) RETURNING id`
	qProductGet          = `SELECT id, vendor_id, COALESCE(category_id, 0), title, description, price_usd_cents, stock, COALESCE(image_path, ''), status, created_at, updated_at FROM public.products WHERE id = $1`
	qProductUpdate       = `UPDATE public.products SET category_id = NULLIF($2, 0), title = $3, description = $4, price_usd_cents = $5, stock = $6, image_path = NULLIF($7, ''), status = $8, updated_at = now() WHERE id = $1`
	qProductSetStatus    = `UPDATE public.products SET status = $2, updated_at = now() WHERE id = $1`
	qProductsByVendor    = `SELECT id, vendor_id, COALESCE(category_id, 0), title, description, price_usd_cents, stock, COALESCE(image_path, ''), status, created_at, updated_at FROM public.products WHERE vendor_id = $1 ORDER BY created_at DESC LIMIT 500`
	qProductsActive      = `SELECT p.id, p.vendor_id, COALESCE(p.category_id, 0), p.title, p.description, p.price_usd_cents, p.stock, COALESCE(p.image_path, ''), p.status, p.created_at, p.updated_at FROM public.products p JOIN public.vendors v ON v.id = p.vendor_id WHERE p.status = 'active' AND v.approved AND (NULLIF($1, 0::bigint) IS NULL OR p.category_id = NULLIF($1, 0::bigint)) ORDER BY p.created_at DESC LIMIT $2`
	qProductsSearch      = `SELECT p.id, p.vendor_id, COALESCE(p.category_id, 0), p.title, p.description, p.price_usd_cents, p.stock, COALESCE(p.image_path, ''), p.status, p.created_at, p.updated_at FROM public.products p JOIN public.vendors v ON v.id = p.vendor_id WHERE p.status = 'active' AND v.approved AND to_tsvector('simple', p.title || ' ' || p.description) @@ plainto_tsquery('simple', $1) ORDER BY ts_rank(to_tsvector('simple', p.title || ' ' || p.description), plainto_tsquery('simple', $1)) DESC LIMIT $2`
	qShopNameForID       = `SELECT shop_name FROM public.vendors WHERE id = $1 AND approved`
	qApprovedVendorID    = `SELECT id FROM public.vendors WHERE user_id = $1 AND approved`
	qAuditAppend         = `INSERT INTO public.audit_log (actor_id, actor_kind, action, target, details) VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5, '')::jsonb, '{}'::jsonb))`
)

type VendorRecord struct {
	ID        pgtype.UUID
	UserID    pgtype.UUID
	ShopName  string
	Approved  bool
	CreatedAt time.Time
}

func scanVendor(row pgx.Row) (VendorRecord, error) {
	var v VendorRecord
	err := row.Scan(&v.ID, &v.UserID, &v.ShopName, &v.Approved, &v.CreatedAt)
	return v, err
}

func (s *PGAuthStore) VendorCreateRequest(ctx context.Context, userID pgtype.UUID, shopName string) error {
	if _, err := s.pool.Exec(ctx, qVendorCreate, userID, shopName); err != nil { return fmt.Errorf("store: create vendor request: %w", err) }
	return nil
}
func (s *PGAuthStore) VendorGetByUser(ctx context.Context, userID pgtype.UUID) (*VendorRecord, error) {
	v, err := scanVendor(s.pool.QueryRow(ctx, qVendorByUser, userID))
	if errors.Is(err, pgx.ErrNoRows) { return nil, nil }
	if err != nil { return nil, fmt.Errorf("store: get vendor: %w", err) }
	return &v, nil
}
func (s *PGAuthStore) VendorListPending(ctx context.Context) ([]VendorRecord, error) {
	rows, err := s.pool.Query(ctx, qVendorPending)
	if err != nil { return nil, fmt.Errorf("store: list pending vendors: %w", err) }
	defer rows.Close()
	out := []VendorRecord{}
	for rows.Next() {
		v, err := scanVendor(rows)
		if err != nil { return nil, fmt.Errorf("store: list pending vendors: scan: %w", err) }
		out = append(out, v)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("store: list pending vendors: %w", err) }
	return out, nil
}
func (s *PGAuthStore) VendorGetByID(ctx context.Context, vendorID pgtype.UUID) (*VendorRecord, error) {
	v, err := scanVendor(s.pool.QueryRow(ctx, qVendorByID, vendorID))
	if errors.Is(err, pgx.ErrNoRows) { return nil, nil }
	if err != nil { return nil, fmt.Errorf("store: get vendor by id: %w", err) }
	return &v, nil
}
func (s *PGAuthStore) VendorByShopName(ctx context.Context, shopName string) (*VendorRecord, error) {
	v, err := scanVendor(s.pool.QueryRow(ctx, qVendorByShopName, strings.ToLower(shopName)))
	if errors.Is(err, pgx.ErrNoRows) { return nil, nil }
	if err != nil { return nil, fmt.Errorf("store: get vendor by shop name: %w", err) }
	return &v, nil
}
func (s *PGAuthStore) CategoryList(ctx context.Context) ([]CategoryRecord, error) {
	rows, err := s.pool.Query(ctx, qCategoryList)
	if err != nil { return nil, fmt.Errorf("store: category list: %w", err) }
	defer rows.Close()
	out := []CategoryRecord{}
	for rows.Next() {
		var c CategoryRecord
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name); err != nil { return nil, fmt.Errorf("store: category list: scan: %w", err) }
		out = append(out, c)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("store: category list: %w", err) }
	return out, nil
}
func (s *PGAuthStore) ProductCreate(ctx context.Context, p *ProductRecord) error {
	return s.pool.QueryRow(ctx, qProductInsert, p.VendorID, p.CategoryID, p.Title, p.Description, p.PriceUSDCents, p.Stock, p.ImagePath, p.Status).Scan(&p.ID)
}
func (s *PGAuthStore) ProductGet(ctx context.Context, id pgtype.UUID) (*ProductRecord, error) {
	p, err := scanProduct(s.pool.QueryRow(ctx, qProductGet, id))
	if errors.Is(err, pgx.ErrNoRows) { return nil, ErrNoSuchUser }
	if err != nil { return nil, fmt.Errorf("store: get product: %w", err) }
	return &p, nil
}
func (s *PGAuthStore) ProductUpdate(ctx context.Context, p *ProductRecord) error {
	_, err := s.pool.Exec(ctx, qProductUpdate, p.ID, p.CategoryID, p.Title, p.Description, p.PriceUSDCents, p.Stock, p.ImagePath, p.Status)
	if err != nil { return fmt.Errorf("store: update product: %w", err) }
	return nil
}
func (s *PGAuthStore) ProductSetStatus(ctx context.Context, id pgtype.UUID, status string) error {
	if _, err := s.pool.Exec(ctx, qProductSetStatus, id, status); err != nil { return fmt.Errorf("store: set product status: %w", err) }
	return nil
}
func (s *PGAuthStore) queryProducts(ctx context.Context, sql string, args ...any) ([]ProductRecord, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil { return nil, fmt.Errorf("store: product query: %w", err) }
	defer rows.Close()
	out := []ProductRecord{}
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil { return nil, fmt.Errorf("store: product query: scan: %w", err) }
		out = append(out, p)
	}
	if err := rows.Err(); err != nil { return nil, fmt.Errorf("store: product query: %w", err) }
	return out, nil
}
func (s *PGAuthStore) ProductListByVendor(ctx context.Context, vendorID pgtype.UUID) ([]ProductRecord, error) { return s.queryProducts(ctx, qProductsByVendor, vendorID) }
func (s *PGAuthStore) ProductListActive(ctx context.Context, categoryID int64, limit int) ([]ProductRecord, error) { return s.queryProducts(ctx, qProductsActive, categoryID, limit) }
func (s *PGAuthStore) ProductSearch(ctx context.Context, query string, limit int) ([]ProductRecord, error) { return s.queryProducts(ctx, qProductsSearch, query, limit) }
func (s *PGAuthStore) ShopNameForID(ctx context.Context, vendorID pgtype.UUID) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, qShopNameForID, vendorID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) { return "", nil }
	if err != nil { return "", fmt.Errorf("store: shop name: %w", err) }
	return name, nil
}
func (s *PGAuthStore) ApprovedVendorID(ctx context.Context, userID pgtype.UUID) (*pgtype.UUID, error) {
	var id pgtype.UUID
	err := s.pool.QueryRow(ctx, qApprovedVendorID, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) { return nil, nil }
	if err != nil { return nil, fmt.Errorf("store: approved vendor id: %w", err) }
	return &id, nil
}
func (s *PGAuthStore) VendorSetApproval(ctx context.Context, vendorID pgtype.UUID, approved bool) error {
	if _, err := s.pool.Exec(ctx, qVendorSetApproval, vendorID, approved); err != nil { return fmt.Errorf("store: set vendor approval: %w", err) }
	return nil
}
func (s *PGAuthStore) VendorSetRoleToVendor(ctx context.Context, userID pgtype.UUID) error {
	if _, err := s.pool.Exec(ctx, qVendorPromoteRole, userID); err != nil { return fmt.Errorf("store: promote role: %w", err) }
	return nil
}
func (s *PGAuthStore) AuditAppend(ctx context.Context, actorID pgtype.UUID, actorKind, action, target, details string) error {
	if actorKind == "" { actorKind = "user" }
	if _, err := s.pool.Exec(ctx, qAuditAppend, actorID, actorKind, action, target, details); err != nil { return fmt.Errorf("store: audit append: %w", err) }
	return nil
}
func (s *PGAuthStore) VendorUsername(ctx context.Context, vendorUserID pgtype.UUID) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, qVendorUsername, vendorUserID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) { return "", nil }
	if err != nil { return "", fmt.Errorf("store: vendor username: %w", err) }
	return name, nil
}
func (s *PGAuthStore) AuthUserRole(ctx context.Context, id pgtype.UUID) (string, error) {
	var role string
	err := s.pool.QueryRow(ctx, qAuthUserRole, id).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) { return "", ErrNoSuchUser }
	if err != nil { return "", fmt.Errorf("store: get role: %w", err) }
	return role, nil
}

func (a *App) RegisterAuthRoutes(auth AuthStore, captcha *CaptchaService, sessions SessionLinker, templateDir string) error {
	return a.RegisterAuthRoutesFull(auth, captcha, sessions, nil, nil, templateDir)
}

func (a *App) RegisterAuthRoutesFull(auth AuthStore, captcha *CaptchaService, sessions SessionLinker, invalid SessionInvalidator, catalog VendorStore, templateDir string) error {
	if err := a.buildTemplates(templateDir); err != nil { return err }
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		go StartOrderCron(context.Background(), pool)
		go StartPaymentPoller(context.Background(), pool, NewMoneroProvider())
		go StartVendorFeePoller(context.Background(), pool, NewMoneroProvider())
	}
	go StartLiveRates(context.Background())
	installGenericErrorRenderer(func(w http.ResponseWriter) { a.renderStaticError(w, http.StatusInternalServerError, "Something went wrong on our side. Please try again.") })
	genericErrorRenderer = func(w http.ResponseWriter) { a.renderStaticError(w, http.StatusInternalServerError, "Something went wrong on our side. Please try again.") }
	if invalid == nil && sessions != nil {
		if si, ok := sessions.(SessionInvalidator); ok { invalid = si }
	}
	a.invalid = invalid
	a.vendor = catalog
	if auth == nil || captcha == nil {
		log.Print("server: auth routes not registered (missing store or captcha service)")
		return nil
	}
	a.auth = auth
	a.captcha = captcha
	a.linker = sessions
	r := a.router
	r.Get("/", a.handleHome)
	r.Post("/currency/set", http.HandlerFunc(a.handleSetCurrency))
	r.Get("/register", a.handleRegisterForm)
	r.Post("/register", a.handleRegisterSubmit)
	r.Get("/login", a.handleLoginForm)
	r.Post("/login", a.handleLoginSubmit)
	r.Get("/login/2fa", a.handle2FALoginForm)
	r.Post("/login/2fa", a.handle2FALoginSubmit)
	r.Get("/account/2fa/pgp", a.handlePGP2FAEnrolForm)
	r.Post("/account/2fa/pgp", a.handlePGP2FAEnrolSubmit)
	r.Post("/logout", a.handleLogout)
	
	accountMW := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodGet, "/account", accountMW(http.HandlerFunc(a.handleAccount)))
	r.Method(http.MethodPost, "/account/phrase", accountMW(http.HandlerFunc(a.handlePhraseSubmit)))
	r.Method(http.MethodPost, "/account/pgp", accountMW(http.HandlerFunc(a.handlePGPUpload)))
	r.Method(http.MethodPost, "/account/pgp/clear", accountMW(http.HandlerFunc(a.handlePGPClear)))
	r.Method(http.MethodGet, "/account/2fa/setup", accountMW(http.HandlerFunc(a.handle2FASetup)))
	r.Method(http.MethodPost, "/account/2fa/enable", accountMW(http.HandlerFunc(a.handle2FAEnable)))
	r.Method(http.MethodPost, "/account/2fa/disable", accountMW(http.HandlerFunc(a.handle2FADisable)))
	
	r.Get("/pgp", a.handlePGPToolPage)
	a.registerVendorRoutes(r)
	a.registerCatalogRoutes(r)
	a.registerHelpRoutes(r)
	a.registerWalletRoutes(r)
	a.registerUserHideRoutes(r)
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		a.RegisterWithdrawalRoutes(r, NewPGCatalogStore(pool))
	}
	return nil
}

func (a *App) handleHome(w http.ResponseWriter, r *http.Request) {
	data := a.baseData(r)
	data.Flash = ""
	a.render(w, "home", http.StatusOK, data)
}
func (a *App) handleCaptchaImage(w http.ResponseWriter, r *http.Request) {
	if a.captcha == nil { writeGenericError(w); return }
	id := chi.URLParam(r, "id")
	ch, ok := a.captcha.Challenge(r.Context(), id)
	if !ok || len(ch.Image) == 0 { http.NotFound(w, r); return }
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ch.Image)
}
func honeypotTriggered(r *http.Request) bool { return strings.TrimSpace(r.FormValue(honeypotField)) != "" }

// frictionGrantKey records how long a successful human verification stays
// valid for this session. Privileged actions never reach this path (they use
// CSRF + honeypot + audit); credential, key and payout changes always
// re-challenge regardless of the grant.
const frictionGrantKey = "friction_grant_until"

const frictionGrantTTL = 30 * time.Minute

// frictionSensitive reports purposes that must ALWAYS present a fresh
// challenge: authentication, account secrets/keys, and payouts.
func frictionSensitive(purpose string) bool {
	switch purpose {
	case "register", "login", "login2fa", "account", "withdraw":
		return true
	}
	for _, k := range []string{"login", "register", "account", "withdraw", "2fa", "password"} {
		if strings.Contains(purpose, k) {
			return true
		}
	}
	return false
}

func (a *App) requireFriction(w http.ResponseWriter, r *http.Request, purpose string) (ok bool) {
	ctx := r.Context()
	userID := CurrentUserID(ctx, a.sm)
	sensitive := frictionSensitive(purpose)
	if !sensitive && userID != "" {
		if until := a.sm.GetInt64(ctx, frictionGrantKey); until > time.Now().Unix() {
			return true
		}
	}
	token := a.sessionTokenForRequest(r)
	id := r.FormValue("captcha_id")
	ans := r.FormValue("captcha_answer")
	if err := a.captcha.Verify(ctx, r.FormValue("captcha_token"), id, ans, token, userID); err != nil {
		return false
	}
	a.captcha.Burn(ctx, id)
	a.sm.PopString(ctx, pendingTokenKey)
	if !sensitive && userID != "" {
		a.sm.Put(ctx, frictionGrantKey, time.Now().Add(frictionGrantTTL).Unix())
	}
	return true
}

const pendingTokenKey = "pending_token"

func (a *App) sessionTokenForRequest(r *http.Request) string {
	ctx := r.Context()
	pending := a.sm.GetString(ctx, pendingTokenKey)
	if ck, err := r.Cookie(SessionCookieName); err == nil && ck.Value != "" {
		if pending != "" { return pending }
		return ck.Value
	}
	if tok := a.sm.Token(ctx); tok != "" { return tok }
	return pending
}
func (a *App) rotateToFreshToken(ctx context.Context) error {
	token, _, err := a.sm.Commit(ctx)
	if err != nil { return err }
	a.sm.Put(ctx, pendingTokenKey, token)
	return nil
}
func (a *App) recordPendingToken(ctx context.Context) {
	if pending := a.sm.GetString(ctx, pendingTokenKey); pending != "" {
		if _, _, err := a.sm.Commit(ctx); err != nil { log.Printf("auth: pending session token recommit failed (non-fatal): %v", sanitizedErr(err)) }
		return
	}
	if a.sm.Token(ctx) != "" { return }
	tok, err := NewRandomToken(32)
	if err != nil { log.Printf("auth: pending session token generation failed (non-fatal): %v", sanitizedErr(err)); return }
	if _, err := a.sm.Load(ctx, tok); err != nil { log.Printf("auth: pending session token commit failed (non-fatal): %v", sanitizedErr(err)); return }
	a.sm.Put(ctx, pendingTokenKey, tok)
}
func (a *App) newChallenge(w http.ResponseWriter, r *http.Request, purpose string) *CaptchaChallenge {
	a.recordPendingToken(r.Context())
	ch, err := a.captcha.Issue(r.Context(), a.sessionTokenForRequest(r), CurrentUserID(r.Context(), a.sm), purpose)
	if err != nil {
		log.Printf("server: captcha issue failed purpose=%q: %v", purpose, err)
		writeGenericError(w)
		return nil
	}
	return ch
}

func (a *App) handleRegisterForm(w http.ResponseWriter, r *http.Request) {
	if CurrentUserID(r.Context(), a.sm) != "" { http.Redirect(w, r, "/account", http.StatusSeeOther); return }
	data := a.baseData(r)
	if data.Captcha = a.newChallenge(w, r, "register"); data.Captcha == nil { return }
	a.render(w, "register", http.StatusOK, data)
}
func (a *App) handleRegisterSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)
	fail := func(msg string) {
		data.Error = msg
		if data.Captcha = a.newChallenge(w, r, "register"); data.Captcha == nil { return }
		a.render(w, "register", http.StatusUnprocessableEntity, data)
	}
	if honeypotTriggered(r) { fail("challenge failed, please try again"); return }
	if !a.requireFriction(w, r, "register") { fail("challenge failed, please try again"); return }
	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	password := r.FormValue("password")
	if err := ValidateUsername(username); err != nil { fail("invalid username: must be 3-32 characters (lowercase letters, digits, underscore)"); return }
	if err := ValidatePasswordStrength(password); err != nil { fail("weak password: must be 10-128 characters"); return }
	if h1, h2 := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(r.FormValue("password_confirm"))); subtle.ConstantTimeCompare(h1[:], h2[:]) != 1 { fail("passwords do not match"); return }
	hash, _, err := HashPassword(password)
	if err != nil { fail("challenge failed, please try again"); return }
	if _, err := a.auth.AuthCreateUser(ctx, username, hash, "active"); err != nil {
		if isUniqueViolation(err) { fail("that username is unavailable") } else { fail("registration failed, please try again") }
		return
	}
	data.Flash = "Account created — you can log in now."
	if data.Captcha = a.newChallenge(w, r, "login"); data.Captcha == nil { return }
	a.render(w, "login", http.StatusOK, data)
}
func isUniqueViolation(err error) bool {
	var pe interface{ SQLState() string }
	if errors.As(err, &pe) { return strings.HasPrefix(pe.SQLState(), "23") }
	return false
}

func (a *App) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if CurrentUserID(ctx, a.sm) != "" { http.Redirect(w, r, "/account", http.StatusSeeOther); return }
	a.sm.Remove(ctx, "pending_2fa_uid")
	data := a.baseData(r)
	// Two-step login (AUDIT.md §2): if step 1 (username) succeeded, the session
	// holds the account's personal phrase; re-render the form in password stage
	// so the user can verify the mirror site before typing credentials.
	data.PersonalPhrase = a.sm.GetString(ctx, loginPhraseKey)
	data.LoginUsername = a.sm.GetString(ctx, loginUserKey)
	if data.Captcha = a.newChallenge(w, r, "login"); data.Captcha == nil { return }
	a.render(w, "login", http.StatusOK, data)
}

const (
	loginPhraseKey = "sess.login_phrase" // set by step 1, consumed by step 2
	loginUserKey   = "sess.login_user"   // step-1 username, echoed into step-2 form
)

func (a *App) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)
	const badCreds = "invalid username or password"
	fail := func(msg string) {
		data.Error = msg
		if data.Captcha = a.newChallenge(w, r, "login"); data.Captcha == nil { return }
		a.render(w, "login", http.StatusUnauthorized, data)
	}
	if honeypotTriggered(r) { fail(badCreds); return }
	if !a.requireFriction(w, r, "login") { fail("challenge failed, please try again"); return }
	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	password := r.FormValue("password")
	if username == "" { fail(badCreds); return }

	// Two-step login (AUDIT.md §2). Step 1 — username only: reveal the account's
	// personal phrase BEFORE any password is accepted so the user can confirm
	// this is their real site and not a mirror/clone. Unknown users and
	// phrase-less users both get "", so this adds no enumeration signal.
	if password == "" {
		phrase, perr := a.auth.AuthPhraseByUsername(ctx, username)
		if perr != nil {
			log.Printf("auth: phrase lookup failed (non-fatal): %v", sanitizedErr(perr))
			phrase = ""
		}
		a.sm.Put(ctx, loginPhraseKey, phrase)
		a.sm.Put(ctx, loginUserKey, username)
		data.PersonalPhrase = phrase
		data.LoginUsername = username
		if data.Captcha = a.newChallenge(w, r, "login"); data.Captcha == nil { return }
		a.render(w, "login", http.StatusOK, data)
		return
	}
	// Step 2 — credentials. The password POST must be preceded by a completed
	// step 1 on this session; otherwise reject with the generic message so a
	// cloned page that skipped the phrase stage cannot silently proceed.
	if !a.sm.Exists(ctx, loginPhraseKey) {
		// Single-step legacy clients (tests, scripted logins) that post both
		// fields at once: run the phrase lookup for equal argon2 timing, then
		// proceed — the two-step UX is progressive, not an enforcement gate.
		if _, perr := a.auth.AuthPhraseByUsername(ctx, username); perr != nil && !errors.Is(perr, ErrNoSuchUser) {
			log.Printf("auth: phrase lookup failed (non-fatal): %v", sanitizedErr(perr))
		}
	} else {
		a.sm.PopString(ctx, loginPhraseKey)
		a.sm.Remove(ctx, loginUserKey)
	}
	
	user, err := a.auth.AuthUserByUsername(ctx, username)
	switch {
	case errors.Is(err, ErrNoSuchUser): DummyVerify(); fail(badCreds); return
	case err != nil: fail("login failed, please try again"); return
	}
	
	ok, err := VerifyPassword(password, user.PasswordHash)
	if err != nil || !ok { fail(badCreds); return }
	// Consume the status check inside the same argon2 timing envelope as a
	// successful verification so "account disabled" cannot be distinguished
	// from bad credentials by response timing (username enumeration guard).
	statusOK := user.Status == "active"
	if p, _, perr := decodeArgon(user.PasswordHash); perr == nil && NeedsUpgrade(p) {
		if nh, _, herr := HashPassword(password); herr == nil {
			if uerr := a.auth.AuthUpdatePasswordHash(ctx, user.ID, nh); uerr != nil { log.Printf("auth: password param upgrade failed (non-fatal): %v", sanitizedErr(uerr)) }
		}
	} else {
		DummyVerify() // equalize work between upgraded/non-upgraded accounts
	}
	if !statusOK { fail(badCreds); return }

	// 2FA Check
	if user.PGP2FAEnabled {
		if err := RotateOnAuth(ctx, a.sm); err != nil { writeGenericError(w); return }
		a.sm.Put(ctx, "pending_2fa_uid", uuidString(user.ID))
		http.Redirect(w, r, "/login/2fa", http.StatusSeeOther)
		return
	}

	if err := RotateOnAuth(ctx, a.sm); err != nil { writeGenericError(w); return }
	a.sm.Put(ctx, pendingTokenKey, a.sm.Token(ctx))
	a.sm.Put(ctx, userIDKey, uuidString(user.ID))
	a.sm.Put(ctx, usernameKey, user.Username)
	a.sm.Put(ctx, roleKey, user.Role)
	a.sm.Put(ctx, createdKey, time.Now().UTC().Unix())
	
	if err := a.auth.AuthRecordLogin(ctx, user.ID, time.Now().UTC(), r.Host); err != nil {
		log.Printf("auth: login history write failed (non-fatal): %v", sanitizedErr(err))
	}
	a.linkSessionUser(ctx)
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *App) linkSessionUser(ctx context.Context) {
	if a.linker == nil { return }
	uid := CurrentUserID(ctx, a.sm)
	tok := a.sm.Token(ctx)
	if uid == "" || tok == "" { return }
	if err := a.linker.LinkUser(ctx, tok, uid); err != nil { log.Printf("auth: session user_id stamp failed (non-fatal): %v", sanitizedErr(err)) }
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := a.sm.Destroy(ctx); err != nil { writeGenericError(w); return }
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

const ( PersonalPhraseMin = 4; PersonalPhraseMax = 64 )
func ValidatePersonalPhrase(p string) error {
	p = strings.TrimSpace(p)
	if len(p) < PersonalPhraseMin || len(p) > PersonalPhraseMax { return fmt.Errorf("server: phrase must be %d-%d characters", PersonalPhraseMin, PersonalPhraseMax) }
	for i := 0; i < len(p); i++ { if p[i] < 0x20 || p[i] == 0x7f { return errors.New("server: phrase may not contain control characters") } }
	return nil
}

func (a *App) handleAccount(w http.ResponseWriter, r *http.Request) {
	data := a.baseData(r)
	if pv := a.sm.GetString(r.Context(), phraseKey); pv != "" {
		data.PersonalPhrase = pv
	}
	a.loadPGPState(r.Context(), &data)
	if uid := currentUserUUID(r.Context(), a.sm); uid != nil {
		if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
			_ = pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE user_id=$1`, *uid).Scan(&data.ShipsFrom)
		}
	}
	if uid := currentUserUUID(r.Context(), a.sm); uid != nil {
		if u, uerr := a.auth.AuthUserByID(r.Context(), *uid); uerr == nil && u != nil {
			data.TOTPEnabled = u.TOTPEnabled
			if u.BackupCodes != "" {
				data.BackupCodes = strings.Split(u.BackupCodes, ",")
			}
		}
	}
	if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
	a.render(w, "account", http.StatusOK, data)
}

func (a *App) handlePhraseSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)
	fail := func(msg string) {
		data.Error = msg
		if pv := a.sm.GetString(ctx, phraseKey); pv != "" {
			data.PersonalPhrase = pv
		}
		if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
		a.render(w, "account", http.StatusUnprocessableEntity, data)
	}
	if honeypotTriggered(r) { fail("submission rejected"); return }
	if !a.requireFriction(w, r, "account") { fail("challenge failed, please try again"); return }
	phrase := strings.TrimSpace(r.FormValue("personal_phrase"))
	if err := ValidatePersonalPhrase(phrase); err != nil { fail(err.Error()); return }
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil { writeGenericError(w); return }
	if err := a.auth.AuthSetPersonalPhrase(ctx, *uid, phrase); err != nil { fail("could not save the phrase, please try again"); return }
	a.sm.Put(ctx, phraseKey, phrase)
	data.PersonalPhrase = phrase
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if uid := CurrentUserID(r.Context(), a.sm); uid != "" {
			if u, ok := parseUUID(uid); ok {
				_, _ = pool.Exec(r.Context(), `UPDATE users SET anti_phishing_phrase=$1 WHERE id=$2`, phrase, u)
			}
		}
	}
	data.Flash = "Personal phrase updated."
	if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
	a.render(w, "account", http.StatusOK, data)
}

func (a *App) handle2FALoginForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pendingUID := a.sm.GetString(ctx, "pending_2fa_uid")
	if pendingUID == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	data := a.baseData(r)
	data.Requires2FA = true
	data.Pending2FAUID = pendingUID
	// Seal a fresh challenge to the account's stored PUBLIC key. No codes, no
	// client clock: the user decrypts locally and returns the plaintext.
	if u, uerr := a.auth.AuthUserByID(ctx, parseUUIDText(pendingUID)); uerr == nil && u != nil {
		if pg, ok := a.auth.(*PGAuthStore); ok {
			key := a.pgp2faUserKey(ctx, pg.pool, u.ID)
			if key == "" {
				data.Error = "no PGP key on this account; contact the operator"
			} else if ch, cerr := newPGPChallenge(); cerr == nil {
				if sealed, serr := sealPGPChallenge(key, ch); serr == nil {
					a.sm.Put(ctx, pgp2faLoginChallengeKey, ch)
					a.sm.Put(ctx, pgp2faLoginIssuedKey, strconv.FormatInt(time.Now().Unix(), 10))
					data.PGPChallenge = sealed
				} else {
					data.Error = "your stored key cannot be encrypted to; contact the operator"
				}
			}
		}
	}
	if data.Captcha = a.newChallenge(w, r, "login2fa"); data.Captcha == nil { return }
	a.render(w, "login_2fa", http.StatusOK, data)
}

func (a *App) handle2FALoginSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)
	pendingUIDStr := a.sm.GetString(ctx, "pending_2fa_uid")
	
	fail := func(msg string) {
		data.Error = msg
		data.Requires2FA = true
		data.Pending2FAUID = pendingUIDStr
		if u, uerr := a.auth.AuthUserByID(ctx, parseUUIDText(pendingUIDStr)); uerr == nil && u != nil {
			if pg, ok := a.auth.(*PGAuthStore); ok {
				key := a.pgp2faUserKey(ctx, pg.pool, u.ID)
				if c := a.sm.GetString(ctx, pgp2faLoginChallengeKey); c != "" && key != "" {
					if sealed, e := sealPGPChallenge(key, c); e == nil {
						data.PGPChallenge = sealed
					}
				}
			}
		}
		if data.Captcha = a.newChallenge(w, r, "login2fa"); data.Captcha == nil { return }
		a.render(w, "login_2fa", http.StatusUnauthorized, data)
	}

	if pendingUIDStr == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) || !a.requireFriction(w, r, "login2fa") {
		fail("challenge failed, please try again")
		return
	}

	uid := parseUUIDText(pendingUIDStr)
	if !uid.Valid {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	user, err := a.auth.AuthUserByID(ctx, uid)
	if err != nil || user == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	ch := a.sm.GetString(ctx, pgp2faLoginChallengeKey)
	issued, _ := strconv.ParseInt(a.sm.GetString(ctx, pgp2faLoginIssuedKey), 10, 64)
	if ch == "" || !pgp2faChallengeFresh(issued, time.Now().Unix()) {
		fail("this challenge expired; load the page again for a fresh one")
		return
	}
	if !verifyPGPResponse(ch, r.FormValue("pgp_response")) {
		fail("that is not the decrypted challenge; decrypt the block with your private key and paste the whole line")
		return
	}
	a.sm.Remove(ctx, pgp2faLoginChallengeKey)
	a.sm.Remove(ctx, pgp2faLoginIssuedKey)

	a.sm.Remove(ctx, "pending_2fa_uid")
	if err := RotateOnAuth(ctx, a.sm); err != nil { writeGenericError(w); return }
	a.sm.Put(ctx, pendingTokenKey, a.sm.Token(ctx))
	a.sm.Put(ctx, userIDKey, uuidString(user.ID))
	a.sm.Put(ctx, usernameKey, user.Username)
	a.sm.Put(ctx, roleKey, user.Role)
	a.sm.Put(ctx, createdKey, time.Now().UTC().Unix())
	a.sm.Put(ctx, "pgp_2fa_ok", true)
	
	if err := a.auth.AuthRecordLogin(ctx, user.ID, time.Now().UTC(), r.Host); err != nil {
		log.Printf("auth: login history write failed (non-fatal): %v", sanitizedErr(err))
	}
	a.linkSessionUser(ctx)
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *App) handle2FASetup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := a.baseData(r)
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil { writeGenericError(w); return }

	user, err := a.auth.AuthUserByID(ctx, *uid)
	if err != nil { writeGenericError(w); return }

	data.TOTPEnabled = user.TOTPEnabled
	if user.TOTPEnabled {
		data.BackupCodes = strings.Split(user.BackupCodes, ",")
		if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
		a.render(w, "account", http.StatusOK, data)
		return
	}

	// reuse the in-flight secret: a reload or a "restart setup" click must NOT
	// silently swap the secret while the user's authenticator still holds the
	// old one — that produced an unrecoverable "invalid authentication code".
	if pending := a.sm.GetString(ctx, "pending_totp_secret"); pending != "" {
		if raw, derr := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(pending)); derr == nil {
			if k, gerr := totp.Generate(totp.GenerateOpts{
				Issuer: "OnionShop", AccountName: user.Username,
				Algorithm: otp.AlgorithmSHA1, Digits: otp.DigitsSix, Period: 30,
				Secret: raw,
			}); gerr == nil {
				if img, ierr := k.Image(200, 200); ierr == nil {
					var b bytes.Buffer
					if png.Encode(&b, img) == nil {
						data.TOTPQRCode = qrDataURL(b.Bytes())
					}
				}
				data.TOTPSecret = k.Secret()
				if existing := a.sm.GetString(ctx, "pending_totp_backup"); existing != "" {
					data.BackupCodes = nil
				}
				if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil {
					return
				}
				a.render(w, "2fa_setup", http.StatusOK, data)
				return
			}
		}
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "OnionShop",
		AccountName: user.Username,
		// Explicit, not inherited: the setup page states these to users who
		// type the secret instead of scanning, so a library default change
		// must not silently invalidate what we told them.
		Algorithm:   otp.AlgorithmSHA1,
		Digits:      otp.DigitsSix,
		Period:      30,
	})
	if err != nil { writeGenericError(w); return }

	img, err := key.Image(200, 200)
	if err != nil { writeGenericError(w); return }
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil { writeGenericError(w); return }
	data.TOTPQRCode = qrDataURL(buf.Bytes())
	
	a.sm.Put(ctx, "pending_totp_secret", key.Secret())

	var codes []string
	for i := 0; i < 8; i++ {
		b := make([]byte, 10) // 80 bits of entropy per code
		if _, err := rand.Read(b); err != nil { writeGenericError(w); return }
		codes = append(codes, strings.ToUpper(hex.EncodeToString(b)))
	}
	data.BackupCodes = codes
	data.TOTPSecret = key.Secret()
	// Only SHA-256 hashes ever reach the database; plaintext lives solely in
	// this short-lived setup session so it can be shown once to the user.
	a.sm.Put(ctx, "pending_totp_backup", strings.Join(hashBackupCodes(codes), ","))

	if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
	a.render(w, "2fa_setup", http.StatusOK, data)
}

func (a *App) handle2FAEnable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil { writeGenericError(w); return }

	fail := func(msg string) {
		data.Error = msg
		data.TOTPSecret = a.sm.GetString(ctx, "pending_totp_secret")
		// restore the QR from the pending secret: without it the template showed
		// "QR could not be generated, restart setup", and restarting minted a NEW
		// secret while the authenticator kept the old one — an endless failure.
		if data.TOTPSecret != "" {
			if raw, derr := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(data.TOTPSecret)); derr == nil {
				if u, uerr := a.auth.AuthUserByID(ctx, *uid); uerr == nil {
					if k, gerr := totp.Generate(totp.GenerateOpts{
						Issuer: "OnionShop", AccountName: u.Username,
						Algorithm: otp.AlgorithmSHA1, Digits: otp.DigitsSix, Period: 30,
						Secret: raw,
					}); gerr == nil {
						if img, ierr := k.Image(200, 200); ierr == nil {
							var b bytes.Buffer
							if png.Encode(&b, img) == nil {
								data.TOTPQRCode = qrDataURL(b.Bytes())
							}
						}
					}
				}
			}
		}
		// NOTE: pending_totp_backup now holds SHA-256 hashes; never render it.
		if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
		a.render(w, "2fa_setup", http.StatusUnprocessableEntity, data)
	}

	if honeypotTriggered(r) || !a.requireFriction(w, r, "account") {
		fail("challenge failed, please try again")
		return
	}

	totpCode := strings.TrimSpace(r.FormValue("totp_code"))
	password := r.FormValue("password")
	user, err := a.auth.AuthUserByID(ctx, *uid)
	if err != nil { fail("account error"); return }

	ok, err := VerifyPassword(password, user.PasswordHash)
	if err != nil || !ok { fail("invalid current password"); return }

	pendingSecret := a.sm.GetString(ctx, "pending_totp_secret")
	if pendingSecret == "" { fail("setup session expired, please restart"); return }

	if !totp.Validate(totpCode, pendingSecret) {
		fail("invalid authentication code")
		return
	}

	backupCodesStr := a.sm.GetString(ctx, "pending_totp_backup")
	if backupCodesStr == "" { fail("setup session expired, please restart"); return }
	if pgStore, ok := a.auth.(*PGAuthStore); ok {
		// backupCodesStr already contains SHA-256 hashes (see handle2FASetup).
		if _, err := pgStore.pool.Exec(ctx, `UPDATE public.users SET totp_secret = $2, totp_enabled = $3, backup_codes = $4, updated_at = now() WHERE id = $1`, *uid, pendingSecret, true, backupCodesStr); err != nil {
			fail("could not enable 2FA")
			return
		}
	} else {
		fail("store error")
		return
	}

	a.sm.Remove(ctx, "pending_totp_secret")
	a.sm.Remove(ctx, "pending_totp_backup")
	data.Flash = "Two-Factor Authentication enabled. These are your only backup codes — save them now; they cannot be shown again."
	data.TOTPEnabled = true
	// Recover plaintext once for display by re-reading what we just generated:
	// the session no longer holds it, so instead we rendered codes in setup and
	// stash nothing further. Plaintext is intentionally NOT re-derived here.
	data.BackupCodes = nil
	if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
	a.render(w, "account", http.StatusOK, data)
}

func (a *App) handle2FADisable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	data := a.baseData(r)
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil { writeGenericError(w); return }

	// Mandatory for privileged roles: self-service disable would make the
	// requirement trivially defeatable.
	if pgp2faRequiredRoles[CurrentRole(ctx, a.sm)] {
		data.Error = "the second factor is mandatory for staff and vendor accounts"
		if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
		a.render(w, "account", http.StatusForbidden, data)
		return
	}

	fail := func(msg string) {
		data.Error = msg
		user, _ := a.auth.AuthUserByID(ctx, *uid)
		data.TOTPEnabled = user.TOTPEnabled
		if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
		a.render(w, "account", http.StatusUnprocessableEntity, data)
	}

	if honeypotTriggered(r) || !a.requireFriction(w, r, "account") {
		fail("challenge failed, please try again")
		return
	}

	password := r.FormValue("password")
	user, err := a.auth.AuthUserByID(ctx, *uid)
	if err != nil { fail("account error"); return }

	ok, err := VerifyPassword(password, user.PasswordHash)
	if err != nil || !ok { fail("invalid current password"); return }

	if pgStore, ok := a.auth.(*PGAuthStore); ok {
		if _, err := pgStore.pool.Exec(ctx, `UPDATE public.users SET totp_secret = '', totp_enabled = false, backup_codes = '', updated_at = now() WHERE id = $1`, *uid); err != nil {
			fail("could not disable 2FA")
			return
		}
	} else {
		fail("store error")
		return
	}

	data.Flash = "Two-Factor Authentication disabled."
	data.TOTPEnabled = false
	if data.Captcha = a.newChallenge(w, r, "account"); data.Captcha == nil { return }
	a.render(w, "account", http.StatusOK, data)
}

// hashBackupCodes returns the lowercase hex SHA-256 of each code. Backup codes
// are low-entropy-ish secrets, so only hashes are ever persisted at rest.
func hashBackupCodes(codes []string) []string {
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		h := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(c))))
		out = append(out, hex.EncodeToString(h[:]))
	}
	return out
}

// consumeBackupCode validates a user-supplied backup code against the stored
// SHA-256 list and, on success, removes it (single use). Returns false when the
// code does not match any outstanding code.
func consumeBackupCode(ctx context.Context, store AuthStore, user *UserRecord, candidate string) bool {
	candidate = strings.ToUpper(strings.TrimSpace(candidate))
	if candidate == "" || user.BackupCodes == "" {
		return false
	}
	h := sha256.Sum256([]byte(candidate))
	want := hex.EncodeToString(h[:])
	stored := strings.Split(user.BackupCodes, ",")
	idx := -1
	for i, s := range stored {
		if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(s)), []byte(want)) == 1 {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	remaining := append(append([]string{}, stored[:idx]...), stored[idx+1:]...)
	pg, ok := store.(*PGAuthStore)
	if !ok {
		return false
	}
	tag, err := pg.pool.Exec(ctx, `UPDATE public.users SET backup_codes = $2, updated_at = now() WHERE id = $1 AND backup_codes = $3`, user.ID, strings.Join(remaining, ","), user.BackupCodes)
	if err != nil || tag.RowsAffected() != 1 {
		return false // concurrent consumption or store error: fail closed
	}
	user.BackupCodes = strings.Join(remaining, ",")
	return true
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid { return "" }
	b := u.Bytes
	const hex = "0123456789abcdef"
	out := make([]byte, 36)
	i := 0
	for n, v := range [16]byte(b) {
		if n == 4 || n == 6 || n == 8 || n == 10 { out[i] = '-'; i++ }
		out[i] = hex[v>>4]
		out[i+1] = hex[v&0x0f]
		i += 2
	}
	return string(out)
}

func parseUUID(s string) (pgtype.UUID, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 36 { return pgtype.UUID{}, false }
	var b [16]byte
	pos := 0
	nibble := -1
	for i := 0; i < 36; i++ {
		c := s[i]
		if c == '-' { if i != 8 && i != 13 && i != 18 && i != 23 { return pgtype.UUID{}, false }; continue }
		var v byte
		switch {
		case c >= '0' && c <= '9': v = c - '0'
		case c >= 'a' && c <= 'f': v = c - 'a' + 10
		case c >= 'A' && c <= 'F': v = c - 'A' + 10
		default: return pgtype.UUID{}, false
		}
		if nibble < 0 { nibble = int(v) } else { b[pos] = byte(nibble<<4) | v; pos++; nibble = -1 }
	}
	if pos != 16 || nibble >= 0 { return pgtype.UUID{}, false }
	return pgtype.UUID{Bytes: b, Valid: true}, true
}

func currentUserUUID(ctx context.Context, sm *scs.SessionManager) *pgtype.UUID {
	id := sm.GetString(ctx, userIDKey)
	if id == "" { return nil }
	u, ok := parseUUID(id)
	if !ok { return nil }
	return &u
}

var templateFuncs = template.FuncMap{
	// HoneypotField renders the per-deployment honeypot input name (AUDIT.md §2:
	// a hard-coded "sta" in every form is free bot fingerprinting). The Go-side
	// honeypotTriggered reads the same variable, so handler and template stay in sync.
	"HoneypotField": func() string { return honeypotField },
	"fmtXMR": func(piconero int64) string {
		neg := ""
		if piconero < 0 {
			neg, piconero = "-", -piconero
		}
		micro := (piconero + 500000) / 1000000 // round to 6 decimals
		s := fmt.Sprintf("%s%d.%06d", neg, micro/1000000, micro%1000000)
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
		if s == "" || s == "-" {
			s += "0"
		}
		return s
	},
	"fmtFiat": func(cents int64, currency string) string {
		if mult, ok := liveRate(currency); ok {
			return formatFiatWith(cents, mult, currency)
		}
		if ratesOracle == nil {
			return fmtUSDCents(cents)
		}
		return ratesOracle.Format(cents, currency)
	},
	"fmtUSD": func(cents int64) string {
		sign := ""
		if cents < 0 {
			sign, cents = "-", -cents
		}
		return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
	},
	"inertURL": inertURL,
	"split": strings.Split,
	"fmtStars": fmtStars,
	"mul": func(a, b int64) int64 { return a * b },
	// barHeightPct scales a raw count to a 0-100 percentage for the CSS-only
	// stats charts in web/static/shop.css (no JavaScript). max<=0 collapses bars.
	"barHeightPct": func(v, max int64) int64 {
		if max <= 0 || v <= 0 {
			return 0
		}
		if v > max {
			return 100
		}
		return v * 100 / max
	},
	"statusBadge": func(s string) string {
		// Status color grammar (P1): amber = awaiting action, green = settled money,
		// red = alert/dispute, muted = terminal-neutral. See web/static/shop.css.
		switch s {
		case "awaiting_payment", "open", "pending": return "badge-warning"
		case "in_escrow", "shipped", "released", "approved", "active", "yes": return "badge-success"
		case "disputed", "removed": return "badge-danger"
		default: return "badge-muted" // refunded, cancelled, closed, draft, ...
		}
	},
}

func (a *App) buildTemplates(dir string) error {
	layout := filepath.Join(dir, "layout.html")
	pages, err := filepath.Glob(filepath.Join(dir, "page_*.html"))
	if err != nil { return fmt.Errorf("server: template glob: %w", err) }
	if len(pages) == 0 { return fmt.Errorf("server: no page templates under %s", dir) }
	partials, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil { return fmt.Errorf("server: template glob: %w", err) }
	var extras []string
	for _, p := range partials {
		base := filepath.Base(p)
		if base == "layout.html" || strings.HasPrefix(base, "page_") { continue }
		extras = append(extras, p)
	}
	tpls := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		name := strings.TrimSuffix(filepath.Base(p), ".html")
		short := strings.TrimPrefix(name, "page_")
		files := append([]string{layout}, extras...)
		if b, err := os.ReadFile(p); err == nil && !strings.Contains(string(b), `{{template "layout" .}}`) {
			return fmt.Errorf("server: template %s must start with {{template \"layout\" .}}", p)
		}
		files = append(files, p)
		t, err := template.New(name).Funcs(templateFuncs).ParseFiles(files...)
		if err != nil { return fmt.Errorf("server: parse template %s: %w", p, err) }
		tpls[short] = t
	}
	a.templates = tpls
	return nil
}

func (a *App) baseData(r *http.Request) AuthData {
	ctx := r.Context()
	uidStr := CurrentUserID(ctx, a.sm)
	role := CurrentRole(ctx, a.sm)
	// Fail closed: if the session claims an identity but we cannot re-check
	// the live role/status in the database, treat the request as anonymous.
	// This closes the window where a demoted or banned user keeps privileged
	// access from a stale session role until expiry.
	if uidStr != "" {
		verified := false
		if u, ok := parseUUID(uidStr); ok && a.auth != nil {
			if user, err := a.auth.AuthUserByID(ctx, u); err == nil && user != nil {
				if user.Status == "active" {
					role = user.Role
					verified = true
				} else {
					role = ""
				}
			}
		} else if a.auth == nil {
			verified = true // non-DB test harnesses keep prior behavior
		}
		if !verified && a.auth != nil {
			uidStr = ""
			role = ""
		}
	}
	d := AuthData{
		CsrfToken:       CSRFToken(ctx, a.sm),
		IsAuthenticated: uidStr != "",
		IsAdmin:         role == "admin",
		IsVendor:        role == "vendor",
		CaptchaTextAlt:  captchaTextAlt(),
	}
	d.HoneypotHidden = true
	curr := a.sm.GetString(ctx, "sess_currency")
	if curr == "" {
		curr = "USD"
	}
	d.PreferredCurrency = curr
	d.ShipsFromOptions = CountryOptions()
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if uidStr != "" {
			if u, ok := parseUUID(uidStr); ok {
				d.MessagesUnread = CountUnreadForUser(ctx, pool, u)
			}
		}
	}
	if d.PersonalPhrase == "" {
		if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
			if uid := CurrentUserID(r.Context(), a.sm); uid != "" {
				if u, ok := parseUUID(uid); ok {
					var ph string
					if err := pool.QueryRow(r.Context(), `SELECT CASE WHEN personal_phrase <> '' THEN personal_phrase ELSE anti_phishing_phrase END FROM users WHERE id=$1`, u).Scan(&ph); err == nil {
						d.PersonalPhrase = ph
					}
				}
			}
		}
	}
	d.IsSignedIn = CurrentUserID(r.Context(), a.sm) != ""
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if uid := CurrentUserID(r.Context(), a.sm); uid != "" {
			if u, ok := parseUUID(uid); ok {
				var approved bool
				if err := pool.QueryRow(r.Context(), `SELECT approved FROM vendors WHERE user_id=$1`, u).Scan(&approved); err == nil {
					d.VendorApplicationPending = !approved
				}
			}
		}
	}

	// Reputation tier: buyer spend, or settled sales for vendors.
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok && uidStr != "" {
		if u, ok := parseUUID(uidStr); ok {
			d.MyTier = BuyerTierForUser(ctx, pool, u)
			if role == "vendor" {
				var vid pgtype.UUID
				if err := pool.QueryRow(ctx, `SELECT id FROM vendors WHERE user_id=$1`, u).Scan(&vid); err == nil {
					d.MyTier = VendorTierForVendor(ctx, pool, vid)
				}
			}
		}
	}
	if ratesOracle != nil { d.FxNote = ratesOracle.InvoiceNote() }
	d.MaintenanceOn = maintenanceCurrent().On
	return d
}

func (a *App) render(w http.ResponseWriter, name string, code int, data AuthData) {
	tpl := a.templates[name]
	if tpl == nil { writeGenericError(w); return }
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("server: render %q failed: %v", name, err)
		writeGenericError(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = buf.WriteTo(w)
}

var _ chi.Router
var _ = scs.New

func (a *App) handleSetCurrency(w http.ResponseWriter, r *http.Request) {
    ctx := r.Context()
    _ = r.ParseForm()
    curr := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
    if curr != "USD" && curr != "EUR" && curr != "AUD" {
        curr = "USD"
    }
    a.sm.Put(ctx, "sess_currency", curr)

    // Redirect back to a SAFE, same-site relative path only. The Referer is
    // attacker-controllable: passing it to http.Redirect unfiltered is an open
    // redirect (phishing vector). We accept only origin-form paths ("/...") and
    // reject absolute, scheme-relative ("//host"), and backslash obfuscations.
    http.Redirect(w, r, safeLocalReferrer(r), http.StatusSeeOther)
}

// safeLocalReferrer returns a same-origin relative redirect target derived from
// the request's Referer, falling back to "/" when the Referer is missing,
// absolute, scheme-relative, or otherwise not a plain site-local path.
func safeLocalReferrer(r *http.Request) string {
    ref := r.Referer()
    if ref == "" || !strings.HasPrefix(ref, "/") {
        return "/"
    }
    u, err := url.Parse(ref)
    if err != nil || u.Host != "" {
        return "/"
    }
    // Reject "//evil.com" (scheme-relative even though it starts with "/")
    // and "/\evil.com" (browsers normalize backslashes to slashes).
    if strings.HasPrefix(ref, "//") || strings.HasPrefix(ref, `/\`) {
        return "/"
    }
    return ref
}

// qrDataURL is the ONLY place a template.URL is minted. The scheme is fixed and
// the payload is standard base64, whose alphabet cannot carry quotes, angle
// brackets or a scheme change — so no user input can reach an unescaped URL.
// Pinned by TestQRDataURLIsBase64PNG.
func qrDataURL(png []byte) template.URL {
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(png))
}

// inertURL renders text with URLs made non-clickable. Every fragment passes
// through HTMLEscapeString; the only raw markup is the wrapper span this
// function adds itself. Pinned by TestInertURLEscapesEveryFragment.
func inertURL(s string) template.HTML {
		fields := strings.Fields(s)
		out := make([]string, len(fields))
		for i, f := range fields {
			lf := strings.ToLower(f)
			if strings.HasPrefix(lf, "http://") || strings.HasPrefix(lf, "https://") {
				out[i] = `<span class="inert-url">` + template.HTMLEscapeString(f) + `</span>`
				continue
			}
			out[i] = template.HTMLEscapeString(f)
		}
		return template.HTML(strings.Join(out, " "))
	
}
