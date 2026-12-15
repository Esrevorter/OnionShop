package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// U-150: the pool authenticates as a superuser LOGIN role and drops to onionshop_app
// (NOLOGIN, NOSUPERUSER) in AfterConnect. That drop is the ONLY thing containing SQL
// injection, and it had no test — just a migration comment and one code line. This
// pins it behaviourally: the effective role must be onionshop_app, and regaining the
// superuser role must be refused. U-153: this connects as the RUNTIME login role,
// because SET ROLE is governed by session_user — from a superuser session the drop
// is reversible, which the existing U-38 test does not cover.
func TestU150PooledSessionIsNotSuperuser(t *testing.T) {
	dsn := os.Getenv("ONIONSHOP_APP_DSN")
	if dsn == "" || !strings.Contains(dsn, "money_test") {
		t.Skip("ONIONSHOP_APP_DSN must target money_test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := OpenDB(ctx, DBConfig{URL: dsn})
	if err != nil {
		t.Fatalf("U-150: open: %v", err)
	}
	defer pool.Close()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("U-150: acquire: %v", err)
	}
	defer conn.Release()

	var role string
	var super bool
	if err := conn.QueryRow(ctx, `SELECT current_user, (SELECT rolsuper FROM pg_roles WHERE rolname=current_user)`).Scan(&role, &super); err != nil {
		t.Fatalf("U-150: role probe: %v", err)
	}
	if role != "onionshop_app" {
		t.Fatalf("U-150: pooled session runs as %q, want onionshop_app — the privilege drop did not happen", role)
	}
	if super {
		t.Fatalf("U-150: pooled session role %q is SUPERUSER; injection would be unconstrained", role)
	}
	// Regaining the login role must be refused. If the drop were removed, the session
	// would already BE onionshop and this would succeed.
	if _, err := conn.Exec(ctx, `SET ROLE onionshop`); err == nil {
		t.Fatal("U-150: the session could regain the superuser login role — containment is broken")
	}
	// A superuser-only capability must be unavailable.
	var canExec bool
	if err := conn.QueryRow(ctx, `SELECT pg_has_role(current_user,'pg_execute_server_program','MEMBER')`).Scan(&canExec); err != nil {
		t.Fatalf("U-150: program-role probe: %v", err)
	}
	if canExec {
		t.Fatal("U-150: pooled role can COPY ... TO PROGRAM (container command execution)")
	}
}
