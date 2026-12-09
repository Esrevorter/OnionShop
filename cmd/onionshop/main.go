// Command onionshop is the OnionShop HTTP server and background workers.
// OpSec policy (SECURITY_AND_OPSEC.md §4): the clear-text listener must never
// be reachable off-box. On bare-metal/systemd deployments that means loopback
// only — the Tor daemon fronts it as a v3 hidden service. In containerized
// deployments (docker-compose) the app container carries NET_NEVER so its
// network namespace has no route to the outside world: binding there is
// equally contained, and nginx reaches it over the internal compose network.
// See allowContainerBind below.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/redis/go-redis/v9"

	"github.com/example/onionshop/internal/cron"
	"github.com/example/onionshop/internal/server"
	"github.com/example/onionshop/internal/store"
)

const defaultAddr = "127.0.0.1:8080"

// Env vars for the Phase 3 auth surface. SESSION_HASH_KEY is the deployment's
// general-purpose secret (docker-compose.yml, install/install.sh); we derive a
// domain-separated CAPTCHA HMAC key from it rather than demanding a second
// operator-managed secret. ONIONSHOP_TEMPLATE_DIR overrides the template
// location for unusual layouts; the shipped image carries web/templates next
// to the binary's working directory.
const (
	envSessionHashKey = "SESSION_HASH_KEY"
	envTemplateDir    = "ONIONSHOP_TEMPLATE_DIR"
	defaultTemplates  = "web/templates"
)

// captchaKeyFromSessionHash derives the CAPTCHA HMAC key from the deployment
// session secret via SHA-256 (domain separation: rotating SESSION_HASH_KEY to
// invalidate sessions also invalidates outstanding CAPTCHA challenges, which
// is exactly the desired blast radius). ok=false when no secret is configured.
func captchaKeyFromSessionHash(v string) ([]byte, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, false
	}
	sum := sha256.Sum256([]byte("onionshop:captcha:" + v))
	return sum[:], true
}

// netNeverEnv is the opt-in marker set by docker-compose (and any other
// sandbox that provably removes off-box reachability from this process's
// network namespace). Docker itself sets no env var to advertise NET_NEVER,
// so the deployment file must declare it explicitly; the operator opts in
// rather than the guard being silently weakened.
const netNeverEnv = "ONIONSHOP_NET_NEVER"

// allowContainerBind reports whether binding outside loopback is safe in the
// current environment. It returns true only when ONIONSHOP_NET_NEVER is set
// to a truthy value ("1", "true", "yes"): the compose stack sets it on the
// app container, which runs with NET_NEVER network + internal-only bridge, so
// a non-loopback bind cannot be reached off-box. Everywhere else (bare metal,
// systemd, misconfigured hosts) the strict localhost-only rule still applies.
func allowContainerBind() bool {
	switch strings.ToLower(envOr(netNeverEnv, "")) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// resolveAddr validates the -addr/ONIONSHOP_ADDR target against the OpSec
// bind policy and returns the address to listen on. It is a pure function so
// tests can cover every branch without booting the server.
func resolveAddr(raw string) (string, error) {
	if raw == "" {
		raw = defaultAddr
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "", fmt.Errorf("invalid -addr %q: %w", raw, err)
	}
	loopback := host == "127.0.0.1" || host == "::1" || host == "localhost"
	if loopback {
		return net.JoinHostPort(host, port), nil
	}
	if !allowContainerBind() {
		// Refuse to run if misconfigured toward a public interface.
		return "", fmt.Errorf("refusing to bind to %q: OnionShop must listen on localhost only (SECURITY_AND_OPSEC.md; set %s=1 inside a NET_NEVER container to override)", host, netNeverEnv)
	}
	// Contained-mode normalization: ":8080" or "0.0.0.0:8080" both mean
	// "reachable from my own network namespace". Docker's internal bridge
	// delivers packets addressed to the container's eth0 IP, so we bind the
	// wildcard here — but ONLY when ONIONSHOP_NET_NEVER=1 proves the
	// namespace has no off-box route. The choice stays explicit and loud.
	if host == "" || host == "0.0.0.0" {
		log.Printf("%s=1: binding all interfaces of this contained network namespace on port %s (no off-box route expected — verify with `docker inspect`)", netNeverEnv, port)
		return net.JoinHostPort("0.0.0.0", port), nil
	}
	log.Printf("%s=1: allowing non-loopback bind %q (contained network namespace)", netNeverEnv, net.JoinHostPort(host, port))
	return net.JoinHostPort(host, port), nil
}

func main() {
	// Container healthcheck mode: probe the live listener and exit. Runs
	// before flag parsing so it never touches config, sessions or stores.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck())
	}

	addr := flag.String("addr", envOr("ONIONSHOP_ADDR", ""),
		"TCP listen address (loopback only, unless ONIONSHOP_NET_NEVER=1 in a contained network namespace; defaults to $ONIONSHOP_ADDR, then "+defaultAddr+")")
	unixSock := flag.String("unix-socket", envOr("ONIONSHOP_UNIX", ""),
		"UNIX domain socket path (compose/nginx deployment; empty defaults to TCP -addr)")
	flag.Parse()

	target, err := resolveAddr(*addr)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	deps := server.Deps{StartedAt: time.Now().UTC()}

	// Postgres is mandatory: without it, no auth, no catalog, no orders, no
	// escrow. A nil pool causes RegisterAuthRoutes to silently skip mounting
	// the entire authenticated surface, leaving the market reporting "healthy"
	// while unable to log anyone in. Fail fast and let restart: unless-stopped
	// retry until the database is ready.
	pool, err := store.OpenDBFromEnv(ctx)
	if err != nil {
		log.Fatalf("postgres unavailable — refusing to start without a database: %v", err)
	}
	deps.Pool = pool
	server.SetAlertPool(pool)
	// U-28: mainnet must not credit spendable escrow on fewer than 10 confirmations.
	if nt, nerr := server.DaemonNettype(ctx); nerr == nil && nt == "mainnet" && server.ConfirmationsRequired() < 10 {
		log.Fatalf("xmr: mainnet requires XMR_CONFIRMATIONS_REQUIRED >= 10 (got %d)", server.ConfirmationsRequired())
	}
	defer pool.Close() // pgxpool.Pool.Close() returns no value

	// Redis is used for rate limiting and the session fast path. The session
	// store has a Postgres durable fallback, and rate limiting degrades to
	// fail-open on reads. A missing Redis is survivable; log loudly but start.
	var rdb *redis.Client
	if c, err := store.OpenRedisFromEnv(ctx); err == nil {
		rdb = c
		deps.RDB = rdb
		defer func() { _ = rdb.Close() }() // shutdown-time close; error is not actionable
	} else {
		log.Printf("WARNING: redis unavailable (rate limiting degraded, sessions on postgres fallback): %v", err)
	}

	// Pool is guaranteed non-nil (we fatal'd above if postgres was unavailable).
	// Redis may be nil; FallbackStore handles that by falling back to the
	// Postgres durable mirror for all session operations. Type the variable
	// explicitly as scs.Store so the SessionLinker/SessionInvalidator type
	// assertions below remain valid.
	var sessionStore scs.Store = store.NewFallbackStore(rdb, store.NewSessionFallback(pool))

	app, err := server.New(server.Config{
		Addr:          target,
		UnixSocket:    *unixSock,
		SecureCookies: envOr("ONIONSHOP_SECURE_COOKIES", "true") != "false",
	}, deps, sessionStore)
	if err != nil {
		log.Fatalf("server setup failed: %v", err)
	}

	// Phase 3 auth surface. Templates are mandatory (a boot with unparseable
	// or missing pages fails loudly here). The store is guaranteed non-nil
	// (we fatal'd above if postgres was unavailable), so auth and catalog
	// routes always mount. The CAPTCHA service is always constructed.
	templateDir := envOr(envTemplateDir, defaultTemplates)
	authStore := server.NewPGAuthStore(pool)
	catalogStore := server.NewPGCatalogStore(pool)

	captchaSecret, haveCaptchaKey := captchaKeyFromSessionHash(os.Getenv(envSessionHashKey))
	if !haveCaptchaKey {
		// Dev-only fallback: challenges then live solely for this process
		// lifetime (random key per boot). Production compose/install always
		// sets SESSION_HASH_KEY; loud log, never a silent weakening.
		log.Print("SESSION_HASH_KEY unset: generating ephemeral CAPTCHA secret (dev only)")
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			log.Fatalf("captcha secret generation failed: %v", err)
		}
		captchaSecret = b // 32 raw bytes; NewCaptchaService enforces the >=16-byte floor
	}
	captchaSvc, err := server.NewCaptchaService(rdb, captchaSecret)
	if err != nil {
		log.Fatalf("captcha service setup failed: %v", err)
	}
	// RegisterAuthRoutesFull takes the session store as BOTH the durable
	// linker (stamp sessions.user_id on login) and the invalidator (kill all
	// sessions on role change); store.FallbackStore satisfies both roles and
	// the in-memory scs store stays nil-safe inside the app. The catalog
	// store mounts the Phase 4 storefront.
	sessionLinker, _ := sessionStore.(server.SessionLinker)
	sessionInvalidator, _ := sessionStore.(server.SessionInvalidator)
	if err := app.RegisterAuthRoutesFull(authStore, captchaSvc, sessionLinker, sessionInvalidator, catalogStore, templateDir); err != nil {
		log.Fatalf("auth route registration failed: %v", err)
	}

	go func() {
		if err := app.Serve(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Fatalf("server error: %v", err)
		}
	}()
	// Phase 4 leaderboard worker (ARCHITECTURE.md §9): hourly snapshot
	// rewrite into top_vendors_snapshot so the homepage widget renders a
	// cheap read instead of an aggregate per request. Runs on the same
	// shutdown ctx as the listener.
	server.StartBackgroundWorkers(ctx, pool)
	board := cron.NewLeaderboard(catalogStore, cron.DefaultInterval, 0)
	go board.Run(ctx)

	// Bind policy was already vetted by resolveAddr above: loopback, or a
	// contained-namespace bind under ONIONSHOP_NET_NEVER=1. Log the actual
	// listener bound (UNIX socket if configured, otherwise TCP target) so
	// operators aren't misled by a hardcoded "(TCP)" suffix when the
	// compose deployment uses the socket.
	if *unixSock != "" {
		log.Printf("onionshop listening on unix:%s", *unixSock)
	} else {
		log.Printf("onionshop listening on %s (TCP; bind policy enforced by resolveAddr)", target)
	}

	<-ctx.Done()
	log.Print("shutdown signal received")
}

// envOr returns the value of environment variable key, or fallback when unset
// or empty. Used for every ONIONSHOP_* setting so flags/env stay symmetric.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
