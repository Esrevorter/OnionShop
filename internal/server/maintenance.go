package server

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Maintenance mode is a durable site flag (Postgres) cached in memory, so the
// middleware never touches the database on the request path. Admins keep full
// access; everyone else gets 503 + Retry-After and the status page. Liveness,
// static assets, CAPTCHA and the login surface stay reachable so an operator
// can always sign in and switch it back off.
type maintenanceInfo struct {
	On      bool
	Auto    bool
	Reason  string
	Message string
	ETA     time.Time
	Updated time.Time
}

var maintenanceCache atomic.Value

func maintenanceCurrent() maintenanceInfo {
	v := maintenanceCache.Load()
	if v == nil {
		return maintenanceInfo{}
	}
	m, _ := v.(maintenanceInfo)
	return m
}

func maintenanceStore(m maintenanceInfo) { maintenanceCache.Store(m) }

func maintenanceExempt(path string) bool {
	for _, p := range []string{"/healthz", "/health", "/static/", "/captcha/", "/login", "/auth/", "/canary"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

func (a *App) maintenanceLoad(ctx context.Context) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		return
	}
	rows, err := pool.Query(ctx, `SELECT key, value FROM site_settings
		WHERE key IN ('maintenance','maintenance_message','maintenance_eta','maintenance_reason','maintenance_auto')`)
	if err != nil {
		return
	}
	defer rows.Close()
	m := maintenanceInfo{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) != nil {
			continue
		}
		switch k {
		case "maintenance":
			m.On = v == "on"
		case "maintenance_message":
			m.Message = v
		case "maintenance_reason":
			m.Reason = v
		case "maintenance_auto":
			m.Auto = v == "on"
		case "maintenance_eta":
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				m.ETA = t
			}
		}
	}
	m.Updated = time.Now()
	maintenanceStore(m)
}

var onceMaintenanceLoop sync.Once

func (a *App) maintenanceLoop() {
	if _, ok := a.deps.Pool.(*pgxpool.Pool); !ok {
		return
	}
	onceMaintenanceLoop.Do(func() {
		ctx := appLifecycleCtx
		a.maintenanceLoad(ctx)
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.maintenanceLoad(ctx)
			}
		}
	})
}

func (a *App) maintenanceGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := maintenanceCurrent()
		if !m.On || maintenanceExempt(r.URL.Path) || a.maintenanceAdminVerified(r) {
			next.ServeHTTP(w, r)
			return
		}
		a.renderMaintenance(w, m)
	})
}

func (a *App) renderMaintenance(w http.ResponseWriter, m maintenanceInfo) {
	msg := ""
	if s := strings.TrimSpace(m.Message); s != "" {
		msg = `<p class="note">` + template.HTMLEscapeString(s) + `</p>`
	}
	eta := ""
	if !m.ETA.IsZero() {
		left := time.Until(m.ETA)
		when := m.ETA.UTC().Format("15:04 UTC")
		if left > 0 {
			eta = `<p class="eta">Expected back around <b>` + when + `</b> · about ` +
				strconv.Itoa(int(left.Minutes()+0.5)) + ` minutes from now.</p>`
		} else {
			eta = `<p class="eta">We aimed to be back by <b>` + when + `</b> — nearly there.</p>`
		}
	}
	page := maintenancePage
	if m.Reason == "volatility" {
		page = strings.ReplaceAll(page, "We're repotting the onion.", "Trading is paused while markets settle.")
		page = strings.ReplaceAll(page, "The marketplace is paused for a short while. Please come back at a later time; nothing in escrow is affected and no action is needed from you.", "Cryptocurrency prices are moving unusually fast, so we have paused new orders for everyone's protection. Your escrow funds are safe and untouched, and checkout returns automatically once prices stabilise.")
	}
	page = strings.ReplaceAll(page, "__MESSAGE__", msg)
	page = strings.ReplaceAll(page, "__ETA__", eta)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "300")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(page))
}

// AdminMaintenanceData drives the operator console.
type AdminMaintenanceData struct {
	AuthData
	On            bool
	Message       string
	ETA           string
	Updated       string
	BreakerAuto   bool
	BreakerReason string
	LastMove      string
	Trip          string
	Resume        string
	Window        string
	Calm          string
}

func (a *App) registerMaintenanceRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.Method(http.MethodGet, "/admin/maintenance", admin(http.HandlerFunc(a.handleAdminMaintenance)))
	r.Method(http.MethodPost, "/admin/maintenance", admin(http.HandlerFunc(a.handleAdminMaintenanceSave)))
	r.Method(http.MethodPost, "/admin/maintenance/volatility", admin(http.HandlerFunc(a.handleAdminVolatilitySave)))
	r.Method(http.MethodGet, "/admin/maintenance/preview", admin(http.HandlerFunc(a.handleAdminMaintenancePreview)))
	go a.maintenanceLoop()
	go a.volatilityLoop()
}

func (a *App) handleAdminMaintenance(w http.ResponseWriter, r *http.Request) {
	m := maintenanceCurrent()
	a.maintenanceLoad(r.Context())
	m = maintenanceCurrent()
	data := AdminMaintenanceData{AuthData: a.baseData(r), On: m.On, Message: m.Message}
	if !m.ETA.IsZero() {
		data.ETA = m.ETA.UTC().Format("2006-01-02 15:04 UTC")
	}
	if !m.Updated.IsZero() {
		data.Updated = m.Updated.UTC().Format("15:04:05 UTC")
	}
	m2 := maintenanceCurrent()
	data.BreakerAuto = m2.Auto
	data.BreakerReason = m2.Reason
	if mv, ok := volatilityLastMove.Load().(float64); ok {
		data.LastMove = strconv.FormatFloat(mv, 'f', 2, 64)
	}
	data.Trip, data.Resume, data.Window, data.Calm = "8", "4", "15", "5"
	if rows, err := poolQuerySettings(r.Context(), a); err == nil {
		for k, v := range rows {
			switch k {
			case "volatility_trip_pct":
				data.Trip = v
			case "volatility_resume_pct":
				data.Resume = v
			case "volatility_window_min":
				data.Window = v
			case "volatility_calm_ticks":
				data.Calm = v
			}
		}
	}
	a.renderAs(w, "admin_maintenance", http.StatusOK, data)
}

func poolQuerySettings(ctx context.Context, a *App) (map[string]string, error) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		return nil, context.Canceled
	}
	rows, err := pool.Query(ctx, `SELECT key, value FROM site_settings WHERE key LIKE 'volatility_%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			out[k] = v
		}
	}
	return out, rows.Err()
}

// handleAdminVolatilitySave tunes the breaker with validated bounds (U-30).
func (a *App) handleAdminVolatilitySave(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/maintenance", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	uid := currentUserUUID(r.Context(), a.sm)
	if !ok || uid == nil {
		writeGenericError(w)
		return
	}
	trip, e1 := strconv.ParseFloat(strings.TrimSpace(r.FormValue("trip_pct")), 64)
	resume, e2 := strconv.ParseFloat(strings.TrimSpace(r.FormValue("resume_pct")), 64)
	window, e3 := strconv.Atoi(strings.TrimSpace(r.FormValue("window_min")))
	calm, e4 := strconv.Atoi(strings.TrimSpace(r.FormValue("calm_ticks")))
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil ||
		trip < 0.1 || trip > 100 || resume < 0.1 || resume >= trip ||
		window < 1 || window > 240 || calm < 1 || calm > 60 {
		http.Error(w, "invalid breaker bounds: need 0.1 <= resume < trip <= 100, window 1-240 min, calm 1-60 ticks", http.StatusUnprocessableEntity)
		return
	}
	for k, v := range map[string]string{
		"volatility_trip_pct":   strconv.FormatFloat(trip, 'f', -1, 64),
		"volatility_resume_pct": strconv.FormatFloat(resume, 'f', -1, 64),
		"volatility_window_min": strconv.Itoa(window),
		"volatility_calm_ticks": strconv.Itoa(calm),
	} {
		setSetting(r.Context(), pool, k, v)
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(r.Context(), *uid, "user", "site.volatility.config", "site:volatility", "{}")
	}
	log.Printf("server: volatility breaker tuned by admin (trip=%.2f resume=%.2f window=%d calm=%d)", trip, resume, window, calm)
	http.Redirect(w, r, "/admin/maintenance", http.StatusSeeOther)
}

func (a *App) handleAdminMaintenancePreview(w http.ResponseWriter, r *http.Request) {
	m := maintenanceCurrent()
	if strings.TrimSpace(m.Message) == "" {
		m.Message = "We are upgrading the escrow ledger. Orders in escrow are safe and untouched."
	}
	if m.ETA.IsZero() {
		m.ETA = time.Now().Add(45 * time.Minute)
	}
	a.renderMaintenance(w, m)
}

func (a *App) handleAdminMaintenanceSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/maintenance", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	uid := currentUserUUID(ctx, a.sm)
	if !ok || uid == nil {
		writeGenericError(w)
		return
	}
	on := r.FormValue("state") == "on"
	msg := strings.TrimSpace(r.FormValue("message"))
	if len(msg) > 500 {
		msg = msg[:500]
	}
	eta := ""
	if mins, err := strconv.Atoi(strings.TrimSpace(r.FormValue("eta_minutes"))); err == nil && mins > 0 && on {
		eta = time.Now().Add(time.Duration(mins) * time.Minute).UTC().Format(time.RFC3339)
	}
	state := "off"
	if on {
		state = "on"
	}
	for k, v := range map[string]string{"maintenance": state, "maintenance_message": msg, "maintenance_eta": eta, "maintenance_auto": "off", "maintenance_reason": ""} {
		if _, err := pool.Exec(ctx, `INSERT INTO site_settings (key, value, updated_at) VALUES ($1,$2,now())
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, k, v); err != nil {
			log.Printf("server: maintenance flag write failed (%s): %v", k, err)
			writeGenericError(w)
			return
		}
	}
	a.maintenanceLoad(ctx)
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "site.maintenance."+state, "site:maintenance", "{}")
	}
	log.Printf("server: maintenance mode %s by admin", state)
	http.Redirect(w, r, "/admin/maintenance", http.StatusSeeOther)
}

const maintenancePage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark">
<title>OnionShop — under maintenance</title>
<link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Ccircle cx='16' cy='18' r='11' fill='%23a855f7'/%3E%3Cpath d='M16 7c-2-3-1-5 0-6 1 1 2 3 0 6z' fill='%233ddc84'/%3E%3C/svg%3E">
<style>
:root{
  --bg:#070b09;--bg2:#0c1512;--line:#22423a;--onion:#a855f7;--deep:#6d28d9;
  --hot:#e879f9;--leaf:#3ddc84;--sand:#ffc857;--sand2:#f59e0b;--ink:#e8f3ee;--muted:#9fb3ab;
}
*{box-sizing:border-box;margin:0;padding:0}
html,body{min-height:100%}
body{
  background:
    radial-gradient(1100px 720px at 16% -12%,#14251d 0%,transparent 60%),
    radial-gradient(900px 620px at 90% 112%,#241436 0%,transparent 62%),
    linear-gradient(158deg,var(--bg) 0%,var(--bg2) 56%,#0a0f14 100%);
  color:var(--ink);font:16px/1.6 ui-sans-serif,system-ui,"Segoe UI",Helvetica,Arial,sans-serif;
  display:grid;place-items:center;padding:32px 16px;overflow-x:hidden;
  scrollbar-color:var(--deep) var(--bg2);scrollbar-width:thin;
}
body::-webkit-scrollbar{width:10px}
body::-webkit-scrollbar-track{background:var(--bg2)}
body::-webkit-scrollbar-thumb{background:linear-gradient(var(--onion),var(--deep));border-radius:8px;border:2px solid var(--bg2)}
body::-webkit-scrollbar-thumb:hover{background:var(--hot)}
.aurora{position:fixed;inset:-20%;filter:blur(72px);opacity:.5;pointer-events:none;z-index:0}
.aurora i{position:absolute;border-radius:50%}
.aurora i:nth-child(1){width:44vmax;height:44vmax;left:-8%;top:-12%;background:radial-gradient(circle,#1f4d3a,transparent 65%);animation:drift 27s ease-in-out infinite alternate}
.aurora i:nth-child(2){width:38vmax;height:38vmax;right:-10%;bottom:-14%;background:radial-gradient(circle,#3b1a63,transparent 65%);animation:drift 33s ease-in-out infinite alternate-reverse}
.aurora i:nth-child(3){width:24vmax;height:24vmax;left:44%;top:56%;background:radial-gradient(circle,#7c2d12,transparent 66%);opacity:.45;animation:drift 21s ease-in-out infinite alternate}
@keyframes drift{from{transform:translate3d(0,0,0) scale(1)}to{transform:translate3d(5vmax,4vmax,0) scale(1.14)}}
.grain{position:fixed;inset:0;z-index:1;pointer-events:none;opacity:.06;mix-blend-mode:overlay}
main{position:relative;z-index:2;width:min(94vw,880px);text-align:center}
.eyebrow{letter-spacing:.3em;text-transform:uppercase;font-size:.7rem;font-weight:700;color:var(--sand)}
h1{font-size:clamp(1.7rem,4.8vw,2.6rem);margin:.5rem 0 .5rem;letter-spacing:-.015em}
.lede{color:var(--muted);max-width:52ch;margin:0 auto;font-size:1rem}
.note{margin:18px auto 0;max-width:56ch;padding:.8rem 1.1rem;border-radius:14px;
  border:1px solid #3f2d63;background:linear-gradient(135deg,#1a1030,#140d24);color:#e9d5ff;font-size:.94rem}
.eta{margin:12px auto 0;color:var(--muted);font-size:.9rem}
.eta b{color:var(--leaf);font-weight:600}
.stage{display:grid;grid-template-columns:1fr 1fr;gap:8px;align-items:center;margin:26px auto 6px;max-width:660px}
@media (max-width:620px){.stage{grid-template-columns:1fr;gap:0}}
.stage svg{width:100%;height:auto;display:block;overflow:visible}
#onion{transform-box:fill-box;transform-origin:50% 62%;animation:grow 6s cubic-bezier(.22,.9,.3,1) infinite alternate}
@keyframes grow{from{transform:scale(.9)}to{transform:scale(1.02)}}
.skin{transform-box:fill-box;transform-origin:50% 62%;animation:pulse 3.4s ease-in-out infinite}
.skin.s2{animation-delay:.3s}.skin.s3{animation-delay:.6s}.skin.s4{animation-delay:.9s}
@keyframes pulse{0%,100%{transform:scale(1);opacity:.85}50%{transform:scale(1.05);opacity:1}}
.sprout{transform-box:fill-box;transform-origin:50% 100%;animation:sway 5s ease-in-out infinite}
@keyframes sway{0%,100%{transform:rotate(-4deg)}50%{transform:rotate(5deg)}}
.halo{animation:breathe 3.4s ease-in-out infinite}
@keyframes breathe{0%,100%{opacity:.45}50%{opacity:.9}}
#glass{transform-box:fill-box;transform-origin:50% 50%;animation:turn 14s cubic-bezier(.65,0,.35,1) infinite}
@keyframes turn{0%,72%{transform:rotate(0)}86%,100%{transform:rotate(180deg)}}
.sand-top{transform-box:fill-box;transform-origin:50% 100%;animation:drain 14s linear infinite}
@keyframes drain{0%{transform:scaleY(1)}72%,100%{transform:scaleY(0)}}
.sand-bot{transform-box:fill-box;transform-origin:50% 100%;animation:fill 14s linear infinite}
@keyframes fill{0%{transform:scaleY(0)}72%,100%{transform:scaleY(1)}}
.stream{animation:stream 14s linear infinite}
@keyframes stream{0%,70%{opacity:1}73%,100%{opacity:0}}
.grainfall{animation:fall 1.1s linear infinite}
@keyframes fall{from{transform:translateY(0)}to{transform:translateY(10px)}}
.spore{animation:rise 8s linear infinite;opacity:0}
.spore:nth-of-type(2){animation-delay:1.6s}.spore:nth-of-type(3){animation-delay:3.2s}
.spore:nth-of-type(4){animation-delay:4.8s}.spore:nth-of-type(5){animation-delay:6.4s}
@keyframes rise{0%{transform:translateY(0);opacity:0}14%{opacity:.8}82%{opacity:.3}100%{transform:translateY(-210px);opacity:0}}
.actions{margin-top:22px;display:flex;gap:12px;justify-content:center;flex-wrap:wrap}
.enter{display:inline-block;text-decoration:none;color:#fff;font-weight:700;font-size:.98rem;
  padding:.8rem 2rem;border-radius:999px;border:1px solid var(--line);
  background:linear-gradient(135deg,var(--deep),var(--onion) 55%,var(--hot));
  box-shadow:0 10px 30px -14px rgba(168,85,247,.8);animation:glow 3.4s ease-in-out infinite}
@keyframes glow{0%,100%{box-shadow:0 0 0 0 rgba(168,85,247,.35),0 10px 30px -14px rgba(168,85,247,.8)}50%{box-shadow:0 0 0 9px rgba(168,85,247,0),0 12px 34px -12px rgba(232,121,249,.85)}}
.enter:hover{filter:brightness(1.12)}
.enter:active{transform:scale(.98)}
.enter:focus-visible{outline:2px solid var(--leaf);outline-offset:3px}
.ghost{display:inline-block;text-decoration:none;color:var(--muted);font-size:.9rem;padding:.8rem 1.2rem;border-radius:999px;border:1px solid var(--line)}
.ghost:hover{color:var(--ink);border-color:var(--leaf)}
footer{margin-top:28px;color:var(--muted);font-size:.75rem;letter-spacing:.07em}
footer span{color:var(--leaf)}
@media (prefers-reduced-motion: reduce){
  .aurora i,#onion,.skin,.sprout,.halo,#glass,.sand-top,.sand-bot,.stream,.grainfall,.spore,.enter{animation:none}
  .sand-top{transform:scaleY(.35)}.sand-bot{transform:scaleY(.6)}
}
</style>
</head>
<body>
<div class="aurora" aria-hidden="true"><i></i><i></i><i></i></div>
<svg class="grain" aria-hidden="true"><filter id="n"><feTurbulence type="fractalNoise" baseFrequency="0.85" numOctaves="2" stitchTiles="stitch"/><feColorMatrix type="saturate" values="0"/></filter><rect width="100%" height="100%" filter="url(#n)"/></svg>
<main>
  <p class="eyebrow">OnionShop · service status</p>
  <h1>We're repotting the onion.</h1>
  <p class="lede">The marketplace is paused for a short while. Please come back at a later time; nothing in escrow is affected and no action is needed from you.</p>
  __MESSAGE__
  __ETA__
  <div class="stage">
    <svg viewBox="0 0 300 340" role="img" aria-label="The OnionShop onion, pulsing gently">
      <defs>
        <radialGradient id="bulb" cx="42%" cy="34%" r="78%">
          <stop offset="0%" stop-color="#f0abfc"/><stop offset="34%" stop-color="#c084fc"/>
          <stop offset="72%" stop-color="#7c3aed"/><stop offset="100%" stop-color="#4c1d95"/>
        </radialGradient>
        <linearGradient id="leafg" x1="0" y1="1" x2="0" y2="0">
          <stop offset="0%" stop-color="#16a34a"/><stop offset="100%" stop-color="#86efac"/>
        </linearGradient>
        <filter id="soft" x="-60%" y="-60%" width="220%" height="220%"><feGaussianBlur stdDeviation="13"/></filter>
        <path id="bp" d="M150 84 C 196 110 228 148 228 198 C 228 250 194 286 150 286 C 106 286 72 250 72 198 C 72 148 104 110 150 84 Z"/>
      </defs>
      <circle class="halo" cx="150" cy="200" r="104" fill="#7c3aed" opacity=".5" filter="url(#soft)"/>
      <g fill="#c084fc">
        <circle class="spore" cx="96" cy="268" r="2.6"/><circle class="spore" cx="206" cy="276" r="2"/>
        <circle class="spore" cx="140" cy="284" r="1.8"/><circle class="spore" cx="228" cy="240" r="2.2"/>
        <circle class="spore" cx="74" cy="228" r="2"/>
      </g>
      <g id="onion">
        <g class="sprout">
          <path d="M150 84 C 142 60 144 40 150 26 C 156 40 158 60 150 84 Z" fill="url(#leafg)"/>
          <path d="M150 80 C 132 62 124 48 124 34 C 138 44 146 60 150 80 Z" fill="url(#leafg)" opacity=".8"/>
          <path d="M150 80 C 168 62 176 48 176 34 C 162 44 154 60 150 80 Z" fill="url(#leafg)" opacity=".8"/>
        </g>
        <use class="skin s1" href="#bp" fill="url(#bulb)"/>
        <use class="skin s2" href="#bp" fill="none" stroke="#f0abfc" stroke-opacity=".55" stroke-width="2" transform="translate(150 198) scale(.84) translate(-150 -198)"/>
        <use class="skin s3" href="#bp" fill="none" stroke="#e879f9" stroke-opacity=".5" stroke-width="2" transform="translate(150 198) scale(.68) translate(-150 -198)"/>
        <use class="skin s4" href="#bp" fill="none" stroke="#c084fc" stroke-opacity=".45" stroke-width="2" transform="translate(150 198) scale(.52) translate(-150 -198)"/>
        <ellipse cx="126" cy="156" rx="20" ry="32" fill="#fff" opacity=".14"/>
      </g>
    </svg>
    <svg viewBox="0 0 200 300" role="img" aria-label="An hourglass whose sand runs empty, then turns">
      <defs>
        <linearGradient id="sandg" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="#ffd98a"/><stop offset="100%" stop-color="#f59e0b"/>
        </linearGradient>
        <linearGradient id="frameg" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0%" stop-color="#3ddc84"/><stop offset="60%" stop-color="#a855f7"/><stop offset="100%" stop-color="#ffc857"/>
        </linearGradient>
        <clipPath id="topbulb"><path d="M46 44 H154 L108 146 H92 Z"/></clipPath>
        <clipPath id="botbulb"><path d="M92 154 H108 L154 256 H46 Z"/></clipPath>
        <filter id="glow2" x="-50%" y="-50%" width="200%" height="200%"><feGaussianBlur stdDeviation="6"/></filter>
      </defs>
      <ellipse cx="100" cy="150" rx="76" ry="120" fill="#f59e0b" opacity=".12" filter="url(#glow2)"/>
      <g id="glass">
        <path d="M46 44 H154 L108 146 H92 Z" fill="#0f1a16" stroke="url(#frameg)" stroke-width="2.5" stroke-linejoin="round"/>
        <path d="M92 154 H108 L154 256 H46 Z" fill="#0f1a16" stroke="url(#frameg)" stroke-width="2.5" stroke-linejoin="round"/>
        <g clip-path="url(#topbulb)"><rect class="sand-top" x="46" y="44" width="108" height="102" fill="url(#sandg)"/></g>
        <g clip-path="url(#botbulb)"><rect class="sand-bot" x="46" y="154" width="108" height="102" fill="url(#sandg)"/></g>
        <rect class="stream" x="98" y="146" width="4" height="12" fill="#ffd98a"/>
        <g class="stream grainfall" fill="#ffd98a" opacity=".9">
          <circle cx="100" cy="164" r="1.5"/><circle cx="99" cy="176" r="1.2"/><circle cx="101" cy="188" r="1.3"/>
        </g>
        <rect x="38" y="34" width="124" height="10" rx="5" fill="url(#frameg)"/>
        <rect x="38" y="256" width="124" height="10" rx="5" fill="url(#frameg)"/>
        <rect x="44" y="44" width="4" height="212" fill="#22423a" opacity=".55"/>
        <rect x="152" y="44" width="4" height="212" fill="#22423a" opacity=".55"/>
      </g>
    </svg>
  </div>
  <div class="actions">
    <a class="enter" href="/">Try again now</a>
    <a class="ghost" href="/help">Help &amp; contact</a>
  </div>
  <footer>no javascript · <span>escrow funds are untouched</span> · verify the onion address</footer>
</main>
</body>
</html>`

// O-04: maintenance exemption must not trust a stale session-cached role.
func (a *App) maintenanceAdminVerified(r *http.Request) bool {
	uid := CurrentUserID(r.Context(), a.sm)
	if uid == "" || a.auth == nil {
		return false
	}
	u, ok := parseUUID(uid)
	if !ok {
		return false
	}
	user, err := a.auth.AuthUserByID(r.Context(), u)
	return err == nil && user != nil && user.Status == "active" && user.Role == "admin"
}
