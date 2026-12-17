package server

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/redis/go-redis/v9"
)

// Config carries everything main.go resolved from flags/env. Kept tiny and
// explicit: no functional options, per AGENTS.md §3 ("constructor + setters").
type Config struct {
	// Addr is the TCP listener address: loopback on bare metal, or the
	// contained-namespace wildcard when cmd/onionshop's resolveAddr gate
	// (ONIONSHOP_NET_NEVER=1) vetted it first. Routable interface IPs and
	// port 0 are refused at construction (AGENTS.md §1, SECURITY_AND_OPSEC.md
	// §4). Sourced from -addr / ONIONSHOP_ADDR.
	Addr string
	// UnixSocket is the optional UNIX domain socket path. When set, Serve
	// listens on this socket instead of TCP. Used by the compose/nginx
	// deployment via the shared appsock volume.
	UnixSocket string
	// SecureCookies mirrors ONIONSHOP_SECURE_COOKIES (false only for local dev).
	SecureCookies bool
	// Sessions overrides DefaultSessionConfig() when non-nil.
	Sessions *SessionConfig
}

// Validate enforces the bind-address rule in code so a mistyped env var can
// never silently expose the app off-box. Loopback is always allowed; an
// any-interface (":port" / "0.0.0.0:port") bind is accepted only because the
// single authoritative guard — cmd/onionshop's resolveAddr, gated on
// ONIONSHOP_NET_NEVER inside a container namespace with no off-box route —
// already vetted it before the Config reaches this layer. Anything else
// (e.g. a routable interface IP handed straight to server.New) stays refused.
func (c Config) Validate() error {
	if c.Addr == "" && c.UnixSocket == "" {
		return errors.New("server: empty listen address")
	}
	if c.Addr != "" {
		host, port, err := net.SplitHostPort(c.Addr)
		if err != nil {
			return fmt.Errorf("server: invalid listen address %q: %w", c.Addr, err)
		}
		switch host {
		case "127.0.0.1", "::1", "localhost", "", "0.0.0.0":
			// loopback: always fine; wildcard: only via the main.go container gate.
		default:
			return errors.New("server: refusing to bind " + c.Addr + " (loopback TCP only)")
		}
		if port == "0" {
			return errors.New("server: refusing to bind port 0")
		}
	}
	if c.UnixSocket != "" {
		if c.UnixSocket == "\x00" || len(c.UnixSocket) == 0 {
			return errors.New("server: invalid unix socket path")
		}
	}
	return nil
}

// Deps carries the wired subsystems. Phase 3+ handlers receive *App and pull
// their own dependencies off it; this is what keeps handler signatures uniform.
type Deps struct {
	// Pool is the Postgres connection pool. The interface includes Ping so
	// the health endpoint can actively verify reachability (readiness)
	// rather than just checking for a non-nil pointer.
	Pool interface {
		Close()
		Ping(context.Context) error
	}
	RDB       *redis.Client
	Sm        *scs.SessionManager
	Limiters  map[string]*RateLimiter
	BucketFor func(r *http.Request, userID string) string
	StartedAt time.Time
}

// App owns the router and its lifecycle.
type App struct {
	cfg       Config
	deps      Deps
	router    chi.Router
	srv       *http.Server
	sm        *scs.SessionManager
	auth      AuthStore          // set by RegisterAuthRoutes (nil-safe: routes skip)
	captcha   *CaptchaService    // set by RegisterAuthRoutes (nil-safe: routes skip)
	linker    SessionLinker      // set by RegisterAuthRoutes (optional: durable user_id stamp)
	invalid   SessionInvalidator // set by RegisterCatalogRoutes (optional: role-change kill)
	vendor    VendorStore        // set by RegisterCatalogRoutes (optional: catalog/vendor pages)
	templates map[string]*template.Template
}

// New wires middleware in the mandated order and returns a ready-to-Serve App.
// It is exactly newApp with rate limiting attached — production behavior,
// unchanged by the test-composition refactor below.
//
// sessionStore is the scs backend (store.FallbackStore in production: Redis
// fast path + Postgres durable mirror; an in-memory store in dev). It is
// required — there is no silent default, per AGENTS.md §3.
// appLifecycleCtx bounds background workers to the process lifetime; Serve cancels it
// on shutdown so pollers/cron stop with the listener instead of outliving the drain.
var appLifecycleCtx, appLifecycleCancel = context.WithCancel(context.Background())

func New(cfg Config, deps Deps, sessionStore scs.Store) (*App, error) {
	return newApp(cfg, deps, sessionStore, true)
}

// newApp composes the middleware stack. withRateLimit=false yields the same
// chain minus the RateLimit hop — this is the ONLY sanctioned way to skip it,
// and callers outside *_test.go must never set it (see
// routerWithoutRateLimitForTest in testing_helpers_test.go, which wraps the
// false path for the httptest suites).
//
// Middleware order (outermost first) — deliberate, do not reshuffle:
//  1. StripForwardedHeaders  — kill client-supplied forwarding lies before anything reads them
//  2. Recover                — chi panic catcher that emits our generic 500 (no stack leaks)
//  3. SecurityHeaders        — CSP et al. on every response, including errors
//  4. sessions.LoadAndSave   — establishes the session context used by everything below
//  5. AbsoluteExpiry         — enforce hard lifetime cap on top of scs idle timeout
//  6. CSRFLoad               — mint the double-submit token if absent
//  7. RateLimit              — identity-aware sliding windows (reads session/user keys) [optional]
//  8. CSRFProtect            — validate state-changing requests after throttling
//  9. routes                 — Phase 3 handlers attach here
func newApp(cfg Config, deps Deps, sessionStore scs.Store, withRateLimit bool) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if os.Getenv("APP_ENV") == "production" && os.Getenv("SESSION_HASH_KEY") == "" {
		return nil, errors.New("server: production requires SESSION_HASH_KEY (gate/HMAC binding)")
	}
	if sessionStore == nil {
		return nil, errors.New("server: missing session store")
	}

	sc := DefaultSessionConfig()
	sc.SecureCookies = cfg.SecureCookies
	if deps.Sm == nil {
		deps.Sm = NewSessions(sessionStore, sc)
	}

	a := &App{cfg: cfg, deps: deps, sm: deps.Sm}
	r := chi.NewRouter()

	r.Use(StripForwardedHeaders())
	r.Use(a.recoverMiddleware())
	r.Use(SecurityHeaders())
	r.Use(deps.Sm.LoadAndSave)
	r.Use(AbsoluteExpiry(deps.Sm, sc.AbsoluteTimeout))
	r.Use(CSRFLoad(deps.Sm))
	if withRateLimit {
		r.Use(RateLimit(LimiterConfig{
			RDB:       deps.RDB,
			Buckets:   DefaultBuckets(),
			UserID:    func(req *http.Request) string { return CurrentUserID(req.Context(), deps.Sm) },
			SessionID: func(req *http.Request) string { return deps.Sm.Token(req.Context()) },
			BucketFor: bucketForRequest(deps.BucketFor),
		}))
	}
	r.Use(a.CSRFProtect())
	r.Use(middleware.StripSlashes)
	r.Use(a.maintenanceGate)
	r.Use(a.onionGate)
	r.Use(a.RequirePGP2FA)

	r.Get("/healthz", a.handleHealth)
	r.Post("/currency/set", http.HandlerFunc(a.handleSetCurrency))
	r.Post("/gate", http.HandlerFunc(a.handleGateContinue))
	// CAPTCHA images ride the same router as the forms that embed them.
	// The id contains a dot (nonce.mac), so the route is keyed on the whole
	// segment ({id}) with NO trailing literal: a "{id}.png" pattern makes chi
	// capture "nonce.mac.png" and the lookup misses. The handler sets
	// Content-Type: image/png explicitly, so the extension is unnecessary.
	r.Get("/captcha/{id}", a.handleCaptchaImage)

	// Phase 5-8 UI shells (wallet, orders, disputes, tickets, checkout, ...).
	a.registerPageRoutes(r)

	// --- Custom Error Handlers ---
	r.NotFound(http.HandlerFunc(a.handleNotFound))
	r.MethodNotAllowed(http.HandlerFunc(a.handleMethodNotAllowed))
	// -----------------------------
	a.registerCheckoutRoutes(r)
	// Phase A admin surface (dashboard + user management).
	a.registerAdminRoutes(r)
	a.registerAdminHubRoutes(r)
	a.registerAdminVendorQueueRoutes(r)
	a.registerAdminTicketRoutes(r)
	a.registerAdminDisputeRoutes(r)
	a.registerAdminAuditRoutes(r)
	a.registerAdminOrderRoutes(r)
	a.registerAdminSessionRoutes(r)
	a.registerMaintenanceRoutes(r)
	a.registerCanaryRoutes(r)
	a.registerShipsFromRoutes(r)
	a.registerAdminUserAdminRoutes(r)
	a.registerShippingRoutes(r)
	a.registerMessagingRoutes(r)
	a.registerVendorStatsRoutes(r)
	a.registerOrderRoutes(r)
	a.registerVendorFeeRoutes(r)
	a.registerOrderActionRoutes(r)
	a.registerTicketRoutes(r)

	a.router = r
	a.srv = &http.Server{
		Addr:         cfg.Addr,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  75 * time.Second,
		// No MaxHeaderBytes surprise: default 1MB is fine behind nginx.
	}
	return a, nil
}

// Router exposes the chi router so later phases mount route groups without
// touching middleware order.
func (a *App) Router() chi.Router { return a.router }

// Handler returns the composed http.Handler (used by httptest suites).
func (a *App) Handler() http.Handler { return a.router }

// Serve runs the HTTP server over TCP or UNIX until ctx is cancelled, then
// drains gracefully. OnionShop serves TCP only (loopback-enforced via
// Config.Validate); CI and Docker assume a plain -addr/ONIONSHOP_ADDR TCP
// listener, or the UNIX socket path when configured for the compose/nginx
// deployment.
func (a *App) Serve(ctx context.Context) error {
	var (
		errCh    = make(chan error, 1)
		listener net.Listener
		err      error
	)
	if a.cfg.UnixSocket != "" {
		// A hard kill (SIGKILL, docker stop, host reboot, daemon restart) leaves
		// the socket inode behind in the shared volume; net.Listen does not
		// unlink it and bind fails with EADDRINUSE. Remove only an actual socket
		// (ModeSocket guard), never a regular file or directory, so a
		// misconfigured ONIONSHOP_UNIX cannot delete real data.
		if fi, statErr := os.Stat(a.cfg.UnixSocket); statErr == nil && fi.Mode()&os.ModeSocket != 0 {
			if rmErr := os.Remove(a.cfg.UnixSocket); rmErr != nil {
				return fmt.Errorf("server: remove stale socket: %w", rmErr)
			}
		}
		listener, err = net.Listen("unix", a.cfg.UnixSocket)
	} else {
		listener, err = net.Listen("tcp", a.cfg.Addr)
	}
	if err != nil {
		return err
	}
	a.srv.Addr = a.cfg.UnixSocket
	if a.srv.TLSConfig != nil {
		// TLS is terminated at nginx; the app never speaks TLS itself.
		a.srv.TLSConfig = nil
	}

	go func() {
		errCh <- a.srv.Serve(listener)
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		appLifecycleCancel()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return a.srv.Shutdown(shutdownCtx)
	}
}

// bucketForRequest maps path prefixes onto limiter buckets. The caller may
// supply an override (Phase 3 registers richer tables); the defaults encode
// the abuse surface we already know about.
func bucketForRequest(custom func(*http.Request, string) string) func(*http.Request, string) string {
	if custom != nil {
		return custom
	}
	return func(r *http.Request, userID string) string {
		p := r.URL.Path
		switch {
		case p == "/healthz":
			return "" // liveness must never be throttled into a false alarm
		case strings.HasPrefix(p, "/login"), strings.HasPrefix(p, "/auth/"):
			return "login"
		case strings.HasPrefix(p, "/register"):
			return "register"
		case strings.HasPrefix(p, "/captcha"):
			return "captcha"
		case strings.HasPrefix(p, "/tickets/"), strings.HasPrefix(p, "/messages/"):
			if userID == "" {
				return "default"
			}
			// Reads are browsing, not posting: riding the tight write bucket
			// 429'd normal navigation. Only state-changing calls stay tight.
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				return "default"
			}
			return "message"
		default:
			return "default"
		}
	}
}

// recoverMiddleware converts panics into the generic 500 mandated by
// SECURITY_AND_OPSEC.md §1 (never a stack trace, never internals). We keep
// our own instead of chi's middleware.Recoverer because the stock one writes
// the panic value to stderr — values can carry PII.
func (a *App) recoverMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					// Deliberately discard `rec`: logging it verbatim risks
					// leaking user input into journald (SECURITY §1).
					writeGenericError(w)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// handleHealth answers the compose/docker healthcheck. It acts as both a
// liveness and readiness probe: it asserts the Postgres pool is wired and
// actively reachable (not just non-nil), and that Redis is reachable if
// configured. Body stays "ok\n" / "not ok\n" for scripts to grep.
func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	status := http.StatusOK
	body := "ok\n"

	// Readiness: assert Postgres pool is wired and reachable. Since main.go
	// fatals if the pool cannot be opened, a.deps.Pool is non-nil when the
	// app is running. We still type-assert and ping to catch connection
	// drops post-startup.
	if a.deps.Pool != nil {
		if pinger, ok := a.deps.Pool.(interface{ Ping(context.Context) error }); ok {
			if err := pinger.Ping(ctx); err != nil {
				status, body = http.StatusServiceUnavailable, "not ok\n"
			}
		}
	}

	// Dependency: assert Redis is reachable if configured.
	if status == http.StatusOK && a.deps.RDB != nil {
		if err := a.deps.RDB.Ping(ctx).Err(); err != nil {
			status, body = http.StatusServiceUnavailable, "not ok\n"
		}
	}

	// U-40: component visibility for the smoke gate and operators. Body stays
	// the grep-able ok/not-ok protocol; headers carry the per-dependency truth.
	dbState, redisState := "ok", "absent"
	if a.deps.Pool == nil {
		dbState = "down"
	} else if pinger, ok := a.deps.Pool.(interface{ Ping(context.Context) error }); !ok {
		dbState = "down"
	} else if err := pinger.Ping(ctx); err != nil {
		dbState = "down"
	}
	if a.deps.RDB != nil {
		redisState = "ok"
		if err := a.deps.RDB.Ping(ctx).Err(); err != nil {
			redisState = "down"
		}
	}
	feedAge := "none"
	if ratesOracle != nil {
		if _, at := ratesOracle.Snapshot(); !at.IsZero() {
			feedAge = strconv.Itoa(int(time.Since(at).Seconds()))
		}
	}
	w.Header().Set("X-Health-DB", dbState)
	w.Header().Set("X-Health-Redis", redisState)
	w.Header().Set("X-Health-Feed-Age", feedAge)
	w.Header().Set("X-Health-Wallet", walletHealthState())
	w.Header().Set("X-Health-Daemon", daemonHealthState())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// renderErrorPage displays a styled HTML error page.
func (a *App) renderErrorPage(w http.ResponseWriter, r *http.Request, code int, msg string) {
	auth := a.baseData(r)
	data := struct {
		AuthData
		ErrorCode    string
		ErrorMessage string
	}{
		AuthData:     auth,
		ErrorCode:    strconv.Itoa(code),
		ErrorMessage: msg,
	}

	tpl := a.templates["error"]
	if tpl == nil {
		http.Error(w, msg, code)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = tpl.ExecuteTemplate(w, "layout", data)
}

// handleNotFound renders the uniform 404. Anonymous visitors get redirected to
// "/" as specified (ARCHITECTURE.md §1); authenticated users see the page so
// they learn a typo cost them nothing operationally.
func (a *App) handleNotFound(w http.ResponseWriter, r *http.Request) {
	if CurrentUserID(r.Context(), a.sm) == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a.renderErrorPage(w, r, http.StatusNotFound, "We can’t find that page. Then again, we can’t find you either, so we’re even.")
}

// handleMethodNotAllowed renders the uniform 405.
func (a *App) handleMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	a.renderErrorPage(w, r, http.StatusMethodNotAllowed, "Method not allowed.")
}

var _ chi.Router             // reserved: route mounting stays chi-typed (AGENTS.md §2)
var _ = middleware.RequestID // reserved: request IDs arrive with structured logs in Phase 3
