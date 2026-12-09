package server

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type overpayRow struct {
	IDStr   string
	Kind    string
	Address string
	Gross   int64
	Net     int64
	Status  string
	Reason  string
	TxHash  string
}

type overpayConfigView struct {
	Enabled      string
	AutoCap      int64
	DustMin      int64
	DailyCap     int64
	FeeMarginBps int64
	FeeEstimate  int64
	ConfTiers    string
}

func (a *App) registerOverpayRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.Method(http.MethodGet, "/admin/overpay", admin(http.HandlerFunc(a.handleAdminOverpay)))
	r.Method(http.MethodPost, "/admin/overpay/{id}/approve", admin(http.HandlerFunc(a.handleAdminOverpayApprove)))
	r.Method(http.MethodPost, "/admin/overpay/config", admin(http.HandlerFunc(a.handleAdminOverpayConfig)))
}

func (a *App) overpayPool() (*pgxpool.Pool, bool) {
	p, ok := a.deps.Pool.(*pgxpool.Pool)
	return p, ok
}

func (a *App) handleAdminOverpay(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.overpayPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Rows []overpayRow
		Cfg  overpayConfigView
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `SELECT id, kind, address, gross_piconero, net_piconero, status, reason, COALESCE(tx_hash,'')
		FROM overpay_refunds WHERE status IN ('proposed','exception','failed','approved','accumulated') ORDER BY created_at DESC LIMIT 200`)
	if err == nil {
		for rows.Next() {
			var row overpayRow
			var id pgtype.UUID
			if rows.Scan(&id, &row.Kind, &row.Address, &row.Gross, &row.Net, &row.Status, &row.Reason, &row.TxHash) == nil {
				row.IDStr = uuidString(id)
				data.Rows = append(data.Rows, row)
			}
		}
		rows.Close()
	}
	cfg := LoadOverpayConfig(r.Context(), pool)
	data.Cfg = overpayConfigView{
		Enabled: map[bool]string{true: "1", false: "0"}[cfg.Enabled],
		AutoCap: cfg.AutoCap, DustMin: cfg.DustMin, DailyCap: cfg.DailyCap,
		FeeMarginBps: cfg.FeeMarginBps, FeeEstimate: overpayFeeEstimate(r.Context(), pool),
	}
	if v, ok := overpaySetting(r.Context(), pool, "overpay_refund_conf_tiers"); ok {
		data.Cfg.ConfTiers = v
	}
	a.renderAs(w, "admin_overpay", http.StatusOK, data)
}

func (a *App) handleAdminOverpayApprove(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.overpayPool()
	if !ok {
		writeGenericError(w)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Redirect(w, r, "/admin/overpay", http.StatusSeeOther)
		return
	}
	if _, werr := pool.Exec(r.Context(), `UPDATE overpay_refunds SET status='approved', updated_at=now()
		WHERE id=$1 AND (status IN ('proposed','exception') OR (status='failed' AND reason='broadcast_error' AND COALESCE(tx_hash,'')=''))`, id); werr != nil {
		alertf("high", "ops", "write failed: %v", werr)
	}
	http.Redirect(w, r, "/admin/overpay", http.StatusSeeOther)
}

func (a *App) handleAdminOverpayConfig(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.overpayPool()
	if !ok {
		writeGenericError(w)
		return
	}
	ctx := r.Context()
	set := func(key, val string) {
		if _, serr := pool.Exec(ctx, `INSERT INTO site_settings (key, value, updated_at) VALUES ($1,$2,now())
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, key, val); serr != nil {
			alertf("high", "ops", "overpay write failed: %v", sanitizedErr(serr))
		}
	}
	if v := r.FormValue("enabled"); v == "1" || v == "0" {
		set("overpay_refund_enabled", v)
	}
	for field, key := range map[string]string{
		"auto_cap_xmr":     "overpay_refund_auto_cap_piconero",
		"dust_min_xmr":     "overpay_refund_dust_min_piconero",
		"daily_cap_xmr":    "overpay_refund_daily_cap_piconero",
		"fee_estimate_xmr": "overpay_refund_fee_estimate_piconero",
	} {
		if v := r.FormValue(field); v != "" {
			if p, err := parseDecimalUnits(v, 12); err == nil && p >= 0 {
				set(key, strconv.FormatInt(p, 10))
			}
		}
	}
	if v := r.FormValue("fee_margin"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 1 {
			set("overpay_refund_fee_margin_bps", strconv.FormatInt(int64(f*10000), 10))
		}
	}
	if v := r.FormValue("conf_tiers"); v != "" {
		var t []OverpayConfTier
		if jsonUnmarshalTiers(v, &t) {
			set("overpay_refund_conf_tiers", v)
		}
	}
	http.Redirect(w, r, "/admin/overpay", http.StatusSeeOther)
}
