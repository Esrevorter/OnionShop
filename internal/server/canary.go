package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// U-43 warrant canary. The server NEVER holds the signing key: it verifies an
// offline-signed clearsigned statement against a pinned offline public key and
// displays it. A lapsed canary is a dead-man's-switch: banner for 7 days, then
// durable market shutdown the volatility breaker will not auto-clear.
type canaryInfo struct {
	Issued   time.Time
	Deadline time.Time
	Text     string
}

type canaryBanner struct {
	Active   bool
	Shutdown bool
	DaysLeft int
	Deadline time.Time
}

var canaryBannerCache atomic.Value

func canaryBannerCurrent() canaryBanner {
	v := canaryBannerCache.Load()
	if v == nil {
		return canaryBanner{}
	}
	b, _ := v.(canaryBanner)
	return b
}

// pinnedCanaryKey accepts raw armor or a single-line base64 of the armor (the
// .env-friendly form). Empty means the canary is not configured.
func pinnedCanaryKey() string {
	v := strings.TrimSpace(os.Getenv("CANARY_PGP_PUBKEY"))
	if v == "" {
		return ""
	}
	if strings.Contains(v, "BEGIN PGP") {
		return v
	}
	if dec, err := base64.StdEncoding.DecodeString(v); err == nil {
		return string(dec)
	}
	return v
}

// canaryFingerprint returns the pinned key's fingerprint and whether a key is
// configured but unreadable. The parse error is logged server-side; the console
// must distinguish "unset" from "set but unreadable" — conflating them sent an
// operator chasing the env var when the real fault was a v6 key.
func canaryFingerprint() (string, bool) {
	arm := pinnedCanaryKey()
	if arm == "" {
		return "", false
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(arm))
	if err != nil || len(ring) == 0 {
		log.Printf("canary: pinned CANARY_PGP_PUBKEY is set but unreadable: %v", err)
		return "", true
	}
	return strings.ToUpper(fmt.Sprintf("%x", ring[0].PrimaryKey.Fingerprint)), false
}

func parseCanary(b []byte) (canaryInfo, error) {
	var info canaryInfo
	gotDeadline := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		low := strings.ToLower(line)
		switch {
		case strings.HasPrefix(low, "next-update:"):
			d, err := time.Parse("2006-01-02", strings.TrimSpace(line[len("next-update:"):]))
			if err != nil {
				return canaryInfo{}, fmt.Errorf("canary: bad Next-Update date: %w", err)
			}
			info.Deadline = d.UTC().Add(24*time.Hour - time.Second)
			gotDeadline = true
		case strings.HasPrefix(low, "issued:"):
			if d, err := time.Parse("2006-01-02", strings.TrimSpace(line[len("issued:"):])); err == nil {
				info.Issued = d.UTC()
			}
		}
	}
	if !gotDeadline {
		return canaryInfo{}, errors.New("canary: statement missing Next-Update deadline")
	}
	return info, nil
}

func verifyCanary(signed []byte, armoredPubkey string) (canaryInfo, error) {
	if strings.TrimSpace(armoredPubkey) == "" {
		return canaryInfo{}, errors.New("canary: no pinned public key configured")
	}
	block, _ := clearsign.Decode(signed)
	if block == nil {
		return canaryInfo{}, errors.New("canary: not a clearsigned statement")
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armoredPubkey))
	if err != nil {
		return canaryInfo{}, fmt.Errorf("canary: pinned key unreadable: %w", err)
	}
	if _, err := openpgp.CheckDetachedSignature(ring, bytes.NewReader(block.Bytes), block.ArmoredSignature.Body, nil); err != nil {
		return canaryInfo{}, fmt.Errorf("canary: signature verification failed: %w", err)
	}
	info, err := parseCanary(block.Bytes)
	if err != nil {
		return canaryInfo{}, err
	}
	info.Text = string(signed)
	return info, nil
}

// canaryEnforcement is the pure dead-man's-switch state.
func canaryEnforcement(deadline, now time.Time) string {
	if deadline.IsZero() {
		return "unset"
	}
	if !now.After(deadline) {
		return "fresh"
	}
	if now.After(deadline.Add(7 * 24 * time.Hour)) {
		return "shutdown"
	}
	return "expired"
}

func canarySetMaintenance(ctx context.Context, pool *pgxpool.Pool, state, reason, msg string) {
	setSetting(ctx, pool, "maintenance", state)
	setSetting(ctx, pool, "maintenance_auto", "off")
	setSetting(ctx, pool, "maintenance_reason", reason)
	setSetting(ctx, pool, "maintenance_message", msg)
}

// canaryApply computes state, refreshes the banner cache, and enforces the
// shutdown/clear against the durable maintenance flag. It never clobbers a
// manual or incident pause, and only clears a pause it owns (reason=canary).
func canaryApply(ctx context.Context, pool *pgxpool.Pool, deadline, now time.Time) string {
	state := canaryEnforcement(deadline, now)
	b := canaryBanner{Deadline: deadline}
	switch state {
	case "expired":
		b.Active = true
		rem := deadline.Add(7 * 24 * time.Hour).Sub(now)
		b.DaysLeft = int(math.Ceil(rem.Hours() / 24))
		if b.DaysLeft < 0 {
			b.DaysLeft = 0
		}
	case "shutdown":
		b.Active = true
		b.Shutdown = true
	}
	canaryBannerCache.Store(b)
	var on, reason string
	_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance'`).Scan(&on)
	_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance_reason'`).Scan(&reason)
	if state == "shutdown" {
		if reason != "incident" && !(on == "on" && reason == "canary") {
			canarySetMaintenance(ctx, pool, "on", "canary", "Market paused: the operator canary has lapsed beyond its grace window. See /canary.")
			alertf("critical", "canary", "canary lapsed beyond grace window: market shutdown enforced")
		}
	} else if on == "on" && reason == "canary" {
		canarySetMaintenance(ctx, pool, "off", "", "")
		alertf("info", "canary", "canary fresh again: canary-induced pause cleared")
	}
	return state
}

func (a *App) canaryTick(ctx context.Context, pool *pgxpool.Pool, now time.Time) {
	var ds string
	_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='canary_deadline'`).Scan(&ds)
	var deadline time.Time
	if ds != "" {
		deadline, _ = time.Parse(time.RFC3339, ds)
	}
	canaryApply(ctx, pool, deadline, now)
	a.maintenanceLoad(ctx)
}

var onceCanaryLoop sync.Once

func (a *App) canaryLoop() {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		return
	}
	onceCanaryLoop.Do(func() {
		ctx := appLifecycleCtx
		a.canaryTick(ctx, pool, time.Now())
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.canaryTick(ctx, pool, time.Now())
			}
		}
	})
}

func panicSentenceOK(got, want string) bool {
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (a *App) registerCanaryRoutes(r chi.Router) {
	r.Get("/canary", a.handleCanaryPublic)
	r.Get("/canary.txt", a.handleCanaryText)
	admin := a.RequireRole("admin")
	r.Method(http.MethodGet, "/admin/canary", admin(http.HandlerFunc(a.handleAdminCanary)))
	r.Method(http.MethodPost, "/admin/canary", admin(http.HandlerFunc(a.handleAdminCanaryUpdate)))
	r.Method(http.MethodPost, "/admin/canary/panic", admin(http.HandlerFunc(a.handleAdminCanaryPanic)))
	go a.canaryLoop()
}

type canaryPageData struct {
	AuthData
	CanaryText          string
	CanaryState         string
	CanaryDeadline      string
	CanaryIssued        string
	CanaryFingerprint   string
	CanaryKeyUnreadable bool
	CanaryOwner         string
	CanaryBackup        string
	CanaryError         string
}

func (a *App) canaryData(r *http.Request) canaryPageData {
	d := canaryPageData{AuthData: a.baseData(r)}
	d.CanaryFingerprint, d.CanaryKeyUnreadable = canaryFingerprint()
	d.CanaryOwner = os.Getenv("OWNER")
	d.CanaryBackup = os.Getenv("THEBACKUPOWNER")
	pool, _ := a.deps.Pool.(*pgxpool.Pool)
	var text, ds, is string
	if pool != nil {
		_ = pool.QueryRow(r.Context(), `SELECT value FROM site_settings WHERE key='canary_text'`).Scan(&text)
		_ = pool.QueryRow(r.Context(), `SELECT value FROM site_settings WHERE key='canary_deadline'`).Scan(&ds)
		_ = pool.QueryRow(r.Context(), `SELECT value FROM site_settings WHERE key='canary_issued'`).Scan(&is)
	}
	d.CanaryText = text
	var deadline time.Time
	if ds != "" {
		deadline, _ = time.Parse(time.RFC3339, ds)
	}
	d.CanaryState = canaryEnforcement(deadline, time.Now())
	if !deadline.IsZero() {
		d.CanaryDeadline = deadline.UTC().Format("2006-01-02")
	}
	if is != "" {
		if t, e := time.Parse(time.RFC3339, is); e == nil {
			d.CanaryIssued = t.UTC().Format("2006-01-02")
		}
	}
	return d
}

func (a *App) handleCanaryPublic(w http.ResponseWriter, r *http.Request) {
	a.renderAs(w, "canary", http.StatusOK, a.canaryData(r))
}

func (a *App) handleCanaryText(w http.ResponseWriter, r *http.Request) {
	pool, _ := a.deps.Pool.(*pgxpool.Pool)
	var text string
	if pool != nil {
		_ = pool.QueryRow(r.Context(), `SELECT value FROM site_settings WHERE key='canary_text'`).Scan(&text)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if strings.TrimSpace(text) == "" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("no canary published\n"))
		return
	}
	_, _ = w.Write([]byte(text))
}

func (a *App) handleAdminCanary(w http.ResponseWriter, r *http.Request) {
	a.renderAs(w, "admin_canary", http.StatusOK, a.canaryData(r))
}

func (a *App) handleAdminCanaryUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/canary", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	uid := currentUserUUID(ctx, a.sm)
	if !ok || uid == nil {
		writeGenericError(w)
		return
	}
	info, err := verifyCanary([]byte(r.FormValue("statement")), pinnedCanaryKey())
	if err != nil {
		d := a.canaryData(r)
		d.CanaryError = err.Error()
		a.renderAs(w, "admin_canary", http.StatusUnprocessableEntity, d)
		return
	}
	setSetting(ctx, pool, "canary_text", info.Text)
	setSetting(ctx, pool, "canary_deadline", info.Deadline.UTC().Format(time.RFC3339))
	if !info.Issued.IsZero() {
		setSetting(ctx, pool, "canary_issued", info.Issued.UTC().Format(time.RFC3339))
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "canary.update", "site:canary", "{}")
	}
	alertf("info", "canary", "operator canary updated; next update due %s", info.Deadline.UTC().Format("2006-01-02"))
	a.canaryTick(ctx, pool, time.Now())
	http.Redirect(w, r, "/admin/canary", http.StatusSeeOther)
}

func (a *App) handleAdminCanaryPanic(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/canary", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	uid := currentUserUUID(ctx, a.sm)
	if !ok || uid == nil {
		writeGenericError(w)
		return
	}
	if !panicSentenceOK(r.FormValue("sentence"), os.Getenv("PANIC_SENTENCE")) {
		d := a.canaryData(r)
		d.CanaryError = "Panic sentence did not match (or panic is not configured). No action taken."
		a.renderAs(w, "admin_canary", http.StatusUnprocessableEntity, d)
		return
	}
	canarySetMaintenance(ctx, pool, "on", "incident", "Emergency incident stop engaged by an operator. The market is paused pending review.")
	a.maintenanceLoad(ctx)
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "canary.panic", "site:incident", "{}")
	}
	alertf("critical", "incident", "operator panic sentence accepted: hard incident shutdown engaged")
	http.Redirect(w, r, "/admin/canary", http.StatusSeeOther)
}
