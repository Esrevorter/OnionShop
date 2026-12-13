package server

import (
	"bytes"
	"context"
	"crypto"
	"os"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/jackc/pgx/v5/pgxpool"
)

func canaryTestKey(t *testing.T) (*openpgp.Entity, string) {
	t.Helper()
	ent, err := openpgp.NewEntity("Canary Owner", "", "canary@example.onion", nil)
	if err != nil {
		t.Fatal(err)
	}
	var pub bytes.Buffer
	aw, err := armor.Encode(&pub, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ent.Serialize(aw); err != nil {
		t.Fatal(err)
	}
	_ = aw.Close()
	return ent, pub.String()
}

func canarySign(t *testing.T, ent *openpgp.Entity, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := clearsign.Encode(&buf, ent.PrivateKey, &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// U-43: verification must actually verify — good passes, tamper/wrong-key fail.
func TestFixme4U43CanaryVerify(t *testing.T) {
	ent, pub := canaryTestKey(t)
	body := "OnionShop Canary\nNo compromise. No gag order. I control the keys and infrastructure.\nIssued: 2026-12-11\nNext-Update: 2027-01-11\n"
	signed := canarySign(t, ent, body)
	info, err := verifyCanary(signed, pub)
	if err != nil {
		t.Fatalf("good canary rejected: %v", err)
	}
	if info.Deadline.UTC().Format("2006-01-02") != "2027-01-11" {
		t.Fatalf("deadline parsed wrong: %v", info.Deadline)
	}
	// Tamper the signed body: verification must fail.
	bad := bytes.Replace(signed, []byte("No compromise."), []byte("Compromised."), 1)
	if _, err := verifyCanary(bad, pub); err == nil {
		t.Fatal("tampered canary accepted")
	}
	// Wrong pinned key: verification must fail.
	_, otherPub := canaryTestKey(t)
	if _, err := verifyCanary(signed, otherPub); err == nil {
		t.Fatal("canary accepted under wrong pinned key")
	}
	// Missing deadline: rejected even though signature is valid.
	noDeadline := canarySign(t, ent, "OnionShop Canary\nNo compromise.\nIssued: 2026-12-11\n")
	if _, err := verifyCanary(noDeadline, pub); err == nil {
		t.Fatal("canary without Next-Update accepted")
	}
	// No pinned key configured: rejected.
	if _, err := verifyCanary(signed, ""); err == nil {
		t.Fatal("canary accepted with no pinned key")
	}
}

func TestFixme4U43CanaryEnforcement(t *testing.T) {
	d := time.Date(2026, 12, 11, 23, 59, 59, 0, time.UTC)
	if got := canaryEnforcement(time.Time{}, time.Now()); got != "unset" {
		t.Fatalf("zero deadline must be unset, got %s", got)
	}
	cases := []struct {
		now  time.Time
		want string
	}{
		{d.Add(-time.Hour), "fresh"},
		{d.Add(time.Hour), "expired"},
		{d.Add(6 * 24 * time.Hour), "expired"},
		{d.Add(8 * 24 * time.Hour), "shutdown"},
	}
	for _, c := range cases {
		if got := canaryEnforcement(d, c.now); got != c.want {
			t.Fatalf("now=%v want=%s got=%s", c.now, c.want, got)
		}
	}
	if got := canaryEnforcement(time.Time{}, time.Now()); got != "unset" {
		t.Fatalf("zero deadline must be unset, got %s", got)
	}
}

// U-43: the dead-man's-switch must write a durable canary pause, never clobber
// an incident pause, and clear only its own pause when a fresh canary returns.
func TestFixme4U43CanaryApply(t *testing.T) {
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
	SetAlertPool(p)
	defer SetAlertPool(nil)
	defer func() {
		_, _ = p.Exec(ctx, `DELETE FROM site_settings WHERE key IN ('maintenance','maintenance_reason','maintenance_auto','maintenance_message')`)
	}()
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM operator_alerts WHERE kind IN ('canary','incident')`) }()
	now := time.Now()
	deadline := now.Add(-8 * 24 * time.Hour) // beyond grace
	if st := canaryApply(ctx, p, deadline, now); st != "shutdown" {
		t.Fatalf("want shutdown, got %s", st)
	}
	var on, reason string
	_ = p.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance'`).Scan(&on)
	_ = p.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance_reason'`).Scan(&reason)
	if on != "on" || reason != "canary" {
		t.Fatalf("shutdown not enforced: on=%q reason=%q", on, reason)
	}
	// Fresh canary clears its own pause.
	if st := canaryApply(ctx, p, now.Add(30*24*time.Hour), now); st != "fresh" {
		t.Fatalf("want fresh, got %s", st)
	}
	_ = p.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance'`).Scan(&on)
	if on != "off" {
		t.Fatalf("canary pause not cleared on fresh canary: on=%q", on)
	}
	// Incident pause must survive a fresh canary (never clobbered).
	canarySetMaintenance(ctx, p, "on", "incident", "incident stop")
	canaryApply(ctx, p, now.Add(30*24*time.Hour), now)
	_ = p.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance'`).Scan(&on)
	_ = p.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance_reason'`).Scan(&reason)
	if on != "on" || reason != "incident" {
		t.Fatalf("incident pause clobbered: on=%q reason=%q", on, reason)
	}
}

func TestFixme4U43PanicSentence(t *testing.T) {
	if !panicSentenceOK("exact secret", "exact secret") {
		t.Fatal("exact sentence rejected")
	}
	if panicSentenceOK("exact secret ", "exact secret") {
		t.Fatal("non-exact sentence accepted")
	}
	if panicSentenceOK("anything", "") {
		t.Fatal("panic accepted with no configured sentence")
	}
}
