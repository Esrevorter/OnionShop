package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-38: the app session role must carry no superuser escalation paths.
func TestFixme4U38RoleLeastPrivilege(t *testing.T) {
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
	if _, err := p.Exec(ctx, `SET ROLE onionshop_app`); err != nil {
		t.Fatal("U-38: session role missing (migration 0041):", err)
	}
	defer func() { _, _ = p.Exec(ctx, `RESET ROLE`) }()
	var super, createrole, bypass bool
	if err := p.QueryRow(ctx, `SELECT rolsuper, rolcreaterole, rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&super, &createrole, &bypass); err != nil {
		t.Fatal(err)
	}
	if super || createrole || bypass {
		t.Fatalf("U-38: session role too privileged: super=%v createrole=%v bypassrls=%v", super, createrole, bypass)
	}
	if _, err := p.Exec(ctx, `SELECT count(*) FROM pg_authid`); err == nil {
		t.Fatal("U-38: pg_authid must be unreadable to the session role")
	}
	if _, err := p.Exec(ctx, `COPY (SELECT 1) TO PROGRAM 'id'`); err == nil {
		t.Fatal("U-38: COPY TO PROGRAM must be refused")
	} else if !strings.Contains(err.Error(), "permission") && !strings.Contains(err.Error(), "superuser") {
		t.Fatalf("U-38: unexpected COPY refusal reason: %v", err)
	}
	// DML still works: the role is least-privilege, not broken
	if _, err := p.Exec(ctx, `SELECT count(*) FROM tickets`); err != nil {
		t.Fatal("U-38: session role must still read app tables:", err)
	}
}
