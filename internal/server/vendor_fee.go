package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"os"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ---- store ----

// settingMissingOK reports whether a Scan error is the benign "row not found"
// case (setting never written => zero/disabled) as opposed to a real DB or
// parse failure, which must fail closed.
func settingMissingOK(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

// platformFeeBPS reads the per-sale commission in basis points (100 = 1%).
// On a genuine read/parse error it returns an error; callers must fail closed.
// A missing settings row is treated as 0 (fee disabled), matching the seeded
// default semantics.
func platformFeeBPS(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	var v string
	err := pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='platform_fee_bps'`).Scan(&v)
	if err != nil {
		if settingMissingOK(err) {
			return 0, nil
		}
		log.Printf("ALERT platformFeeBPS: settings read failed: %v", err)
		return 0, err
	}
	n, perr := strconv.ParseInt(v, 10, 64)
	if perr != nil {
		log.Printf("ALERT platformFeeBPS: unparseable value %q: %v", v, perr)
		return 0, fmt.Errorf("platform_fee_bps: %w", perr)
	}
	if n < 0 {
		return 0, nil
	}
	if n > 2000 {
		return 2000, nil
	}
	return n, nil
}

// vendorFeeCents reads the one-time vendor listing fee in USD cents.
// Missing row => 0 (disabled). Real read/parse errors return an error so the
// fee gate fails closed instead of silently treating the fee as disabled.
func vendorFeeCents(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	var v string
	err := pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='vendor_fee_usd_cents'`).Scan(&v)
	if err != nil {
		if settingMissingOK(err) {
			return 0, nil
		}
		log.Printf("ALERT vendorFeeCents: settings read failed: %v", err)
		return 0, err
	}
	n, perr := strconv.ParseInt(v, 10, 64)
	if perr != nil {
		log.Printf("ALERT vendorFeeCents: unparseable value %q: %v", v, perr)
		return 0, fmt.Errorf("vendor_fee_usd_cents: %w", perr)
	}
	if n < 0 {
		return 0, nil
	}
	return n, nil
}

func vendorFeePaidInfo(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) (bool, string) {
	var tx string
	err := pool.QueryRow(ctx, `SELECT COALESCE(tx_hash,'') FROM vendor_fee_payments
	                           WHERE vendor_id=$1 AND status='paid'`, vendorID).Scan(&tx)
	return err == nil, tx
}

type FeeView struct {
	AmountPico int64
	Address    string
	Status     string
	CreatedAt  string
}

func vendorFeeActive(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) *FeeView {
	var f FeeView
	var id pgtype.UUID
	var created interface{}
	err := pool.QueryRow(ctx, `SELECT id, amount_piconero, xmr_address, status, created_at
	                           FROM vendor_fee_payments
	                           WHERE vendor_id=$1 AND status='awaiting_payment'`, vendorID).
		Scan(&id, &f.AmountPico, &f.Address, &f.Status, &created)
	if err != nil {
		return nil
	}
	cs := fmt.Sprintf("%v", created)
	if len(cs) > 16 {
		cs = cs[:16]
	}
	f.CreatedAt = cs
	return &f
}

// vendorFeeSettled is the hard gate: fee disabled (0) or paid. If the fee
// setting itself cannot be read, the gate FAILS CLOSED (returns false): we
// refuse listing rather than silently treating an unreadable fee as disabled.
func vendorFeeSettled(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) bool {
	cents, err := vendorFeeCents(ctx, pool)
	if err != nil {
		log.Printf("ALERT vendorFeeSettled: fee setting unreadable, refusing: %v", err)
		return false
	}
	if cents <= 0 {
		return true
	}
	paid, _ := vendorFeePaidInfo(ctx, pool, vendorID)
	if paid {
		return true
	}
	// Grandfathering: a profile that predates the fee requirement was never issued an
	// invoice (the CHECK constraint forbids zero-value rows, so none can exist).
	// Requiring payment retroactively would lock approved vendors out whenever the
	// operator introduces or changes the fee. Vendors created after the fee was set
	// must still pay.
	var feeSetAt, vendorAt time.Time
	if err := pool.QueryRow(ctx, `SELECT updated_at FROM site_settings WHERE key='vendor_fee_usd_cents'`).Scan(&feeSetAt); err != nil {
		return false
	}
	if err := pool.QueryRow(ctx, `SELECT created_at FROM vendors WHERE id=$1`, vendorID).Scan(&vendorAt); err != nil {
		return false
	}
	return vendorAt.Before(feeSetAt)
}

// ---- routes ----

func (a *App) registerVendorFeeRoutes(r chi.Router) {
	vendorOrAdmin := a.RequireRole("vendor", "admin")
	adminOnly := a.RequireRole("admin")
	r.Method(http.MethodGet, "/vendor/fee", vendorOrAdmin(http.HandlerFunc(a.handleVendorFeeGet)))
	r.Method(http.MethodPost, "/vendor/fee", vendorOrAdmin(http.HandlerFunc(a.handleVendorFeePost)))
	a.registerVendorPayoutRoutes(r)
	r.Method(http.MethodGet, "/admin/settings", adminOnly(http.HandlerFunc(a.handleAdminSettings)))
	r.Method(http.MethodPost, "/admin/settings", adminOnly(http.HandlerFunc(a.handleAdminSettingsPost)))
}

// ---- vendor side ----

type VendorFeeData struct {
	AuthData
	FeeCents int64
	FeeZero  bool
	Paid     bool
	TxHash   string
	Active   *FeeView
}

func (a *App) handleVendorFeeGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	var vid pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM vendors WHERE user_id=$1`, uid).Scan(&vid); err != nil {
		http.Redirect(w, r, "/vendor/apply", http.StatusSeeOther)
		return
	}
	data := VendorFeeData{AuthData: a.baseData(r)}
	feeCents, ferr := vendorFeeCents(ctx, pool)
	if ferr != nil {
		// Fee setting unreadable: render with the error state rather than
		// claiming "fee disabled" (fail closed on truthfulness; the listing
		// gate in vendorRow independently refuses while this persists).
		log.Printf("WARN handleVendorFeeGet: fee setting unreadable: %v", ferr)
		data.FeeCents = -1
		a.renderAs(w, "vendor_fee", http.StatusOK, data)
		return
	}
	data.FeeCents = feeCents
	if data.FeeCents <= 0 {
		data.FeeZero = true
	} else if paid, tx := vendorFeePaidInfo(ctx, pool, vid); paid {
		data.Paid, data.TxHash = true, tx
	} else {
		data.Active = vendorFeeActive(ctx, pool, vid)
	}
	a.renderAs(w, "vendor_fee", http.StatusOK, data)
}

func (a *App) handleVendorFeePost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	var vid pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM vendors WHERE user_id=$1`, uid).Scan(&vid); err != nil {
		http.Redirect(w, r, "/vendor/apply", http.StatusSeeOther)
		return
	}
	cents, cerr := vendorFeeCents(ctx, pool)
	if cerr != nil {
		// Fail closed: cannot invoice when the fee setting is unreadable.
		log.Printf("ALERT handleVendorFeePost: fee setting unreadable: %v", cerr)
		writeGenericError(w)
		return
	}
	if cents <= 0 {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	if paid, _ := vendorFeePaidInfo(ctx, pool, vid); paid {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	if vendorFeeActive(ctx, pool, vid) != nil {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	// F-10: in production the fee invoice must be priced from the live oracle;
	// nil oracle would fall back to the static $150 default — refuse instead.
	if os.Getenv("APP_ENV") == "production" && ratesOracle == nil {
		log.Printf("ALERT server: vendor fee invoice refused, exchange-rate oracle not wired in production")
		writeGenericError(w)
		return
	}
	if os.Getenv("APP_ENV") == "production" && ratesOracle != nil {
		if ready, why := ratesOracle.SettlementReady(); !ready {
			log.Printf("server: vendor fee refused, settlement rate not trustworthy: %s", why)
			writeGenericError(w)
			return
		}
	}
	oracle := ratesOracle
	if oracle == nil {
		oracle = NewExchangeRates()
	}
	pico, fxErr := oracle.USDCentsToPiconero(cents)
	if fxErr != nil || pico <= 0 {
		log.Printf("server: vendor fee pricing refused: %v", sanitizedErr(fxErr))
		writeGenericError(w)
		return
	}
	pico = ((pico + 500000) / 1000000) * 1000000
	var payID pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&payID); err != nil {
		writeGenericError(w)
		return
	}
	addr, _, err := NewMoneroProvider().CreatePaymentAddress(ctx, payID)
	if err != nil || addr == "" {
		log.Printf("server: vendor fee address creation failed: %v", sanitizedErr(err))
		writeGenericError(w)
		return
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO vendor_fee_payments (vendor_id, amount_piconero, xmr_address)
		VALUES ($1,$2,$3)`, vid, pico, addr); err != nil {
		log.Printf("server: vendor fee row insert failed: %v", sanitizedErr(err))
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
}

// ---- admin side ----

type ApplicantView struct {
	Username string
	ShopName string
	Approved bool
	FeeState string
}

type AdminSettingsData struct {
	AuthData
	FeeUSD     string
	FeePercent string
	Applicants []ApplicantView
	Flash      string
}

func (a *App) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	cents, cerr := vendorFeeCents(ctx, pool)
	bps, berr := platformFeeBPS(ctx, pool)
	if cerr != nil {
		log.Printf("WARN handleAdminSettings: fee setting unreadable: %v", cerr)
	}
	if berr != nil {
		log.Printf("WARN handleAdminSettings: bps setting unreadable: %v", berr)
	}
	data := AdminSettingsData{
		AuthData:   a.baseData(r),
		FeeUSD:     fmt.Sprintf("%d.%02d", cents/100, cents%100),
		FeePercent: fmt.Sprintf("%d.%02d", bps/100, bps%100),
	}
	if r.URL.Query().Get("saved") == "1" {
		data.Flash = "Vendor fee updated."
	}
	rows, err := pool.Query(ctx, `
		SELECT u.username, COALESCE(v.shop_name,''), v.approved,
		       COALESCE((SELECT p.status FROM vendor_fee_payments p
		                 WHERE p.vendor_id=v.id ORDER BY p.created_at DESC LIMIT 1),'none')
		FROM vendors v JOIN users u ON u.id=v.user_id
		ORDER BY v.created_at DESC`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var av ApplicantView
			if err := rows.Scan(&av.Username, &av.ShopName, &av.Approved, &av.FeeState); err == nil {
				data.Applicants = append(data.Applicants, av)
			}
		}
	}
	a.renderAs(w, "admin_settings", http.StatusOK, data)
}

func (a *App) handleAdminSettingsPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}
	cents, err := parseDecimalUnitsAllowZero(r.FormValue("fee_usd"), 2)
	if err != nil || cents > 10000000 {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO site_settings(key, value, updated_at) VALUES ('vendor_fee_usd_cents',$1,now())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`,
		strconv.FormatInt(cents, 10)); err != nil {
		writeGenericError(w)
		return
	}
	// Commission: hundredths of a percent ARE basis points (1.00% -> 100).
	if raw := strings.TrimSpace(r.FormValue("fee_percent")); raw != "" {
		bps, perr := parseDecimalUnitsAllowZero(raw, 2)
		if perr != nil || bps > 2000 {
			http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
			return
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO site_settings(key, value, updated_at) VALUES ('platform_fee_bps',$1,now())
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`,
			strconv.FormatInt(bps, 10)); err != nil {
			writeGenericError(w)
			return
		}
	}
	http.Redirect(w, r, "/admin/settings?saved=1", http.StatusSeeOther)
}

// ---- fee poller ----

var onceStartVendorFeePoller sync.Once

func StartVendorFeePoller(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) {
	onceStartVendorFeePoller.Do(func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pollVendorFees(ctx, pool, provider)
			}
		}

	})
}

func pollVendorFees(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) {
	if _, serr := pool.Exec(ctx, `UPDATE vendor_fee_payments SET status='expired'
	                       WHERE status='awaiting_payment' AND created_at < now() - interval '12 hours'`); serr != nil {
		log.Printf("server: fail-soft write failed: %v", sanitizedErr(serr))
	}
	rows, err := pool.Query(ctx, `SELECT id, amount_piconero, xmr_address FROM vendor_fee_payments
	                              WHERE status='awaiting_payment' AND created_at > now() - interval '12 hours'
	                              AND xmr_address IS NOT NULL AND amount_piconero > 0`)
	if err != nil {
		log.Printf("server: vendor fee query failed: %v", sanitizedErr(err))
		return
	}
	defer rows.Close()
	var pending []struct {
		id   pgtype.UUID
		pico int64
		addr string
	}
	for rows.Next() {
		var p struct {
			id   pgtype.UUID
			pico int64
			addr string
		}
		var addr pgtype.Text
		if err := rows.Scan(&p.id, &p.pico, &addr); err != nil {
			log.Printf("xmr: fee row scan failed: %v", sanitizedErr(err))
			continue
		}
		if !addr.Valid || addr.String == "" || p.pico <= 0 {
			continue
		}
		p.addr = addr.String
		pending = append(pending, p)
	}
	if err := rows.Err(); err != nil {
		log.Printf("xmr: fee rows iteration error: %v", sanitizedErr(err))
	}
	log.Printf("xmr: checking %d vendor fee payments", len(pending))
	confReq := 3
	if v := os.Getenv("XMR_CONFIRMATIONS_REQUIRED"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n > 0 {
			confReq = n
		}
	}
	for _, p := range pending {
		paid, tx, err := provider.CheckPayment(ctx, p.id, p.addr, p.pico)
		if err == nil && paid && tx == "" {
			// F-15: never mark paid without a verifiable tx hash; fall through to
			// the ObservedAmount path (which guards on tx2 != "") and log.
			log.Printf("WARN server: vendor fee CheckPayment paid with empty tx for payment %s; ignoring", uuidString(p.id))
			continue
		}
		if err != nil || !paid {
			amt, tx2, conf, found, oerr := provider.ObservedAmount(ctx, p.id, p.addr)
			if oerr != nil || !found || amt < p.pico || conf < confReq {
				continue
			}
			if tx2 == "" {
				continue
			}
			tx = tx2
			if _, err := pool.Exec(ctx, `UPDATE vendor_fee_payments SET status='paid', tx_hash=$1, paid_at=now()
				WHERE id=$2 AND status='awaiting_payment'`, tx, p.id); err != nil {
				continue
			}
			if err := EvaluateVendorFeeOverpay(ctx, pool, provider, p.id, conf, amt); err != nil {
				log.Printf("server: vendor fee overpay eval failed: %v", sanitizedErr(err))
			}
			continue
		}
		if tx == "" {
			log.Printf("server: vendor fee CheckPayment reported paid with empty tx hash for %s; skipping", uuidString(p.id))
			continue
		}
		if _, err := pool.Exec(ctx, `UPDATE vendor_fee_payments
		                             SET status='paid', tx_hash=$1, paid_at=now()
		                             WHERE id=$2 AND status='awaiting_payment'`, tx, p.id); err != nil {
			log.Printf("server: vendor fee mark-paid failed: %v", sanitizedErr(err))
			continue
		}
		log.Printf("server: vendor fee paid for payment %s (tx %s)", uuidString(p.id), tx)
	}
}
