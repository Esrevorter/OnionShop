package server

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func ticketPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestFixme4U15ConcurrentStaffRepliesSerialize(t *testing.T) {
	p := ticketPool(t)
	ctx := context.Background()
	var uid, sid, tid pgtype.UUID
	if err := p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_u_'||left(gen_random_uuid()::text,8),'x','customer','active') RETURNING id`).Scan(&uid); err != nil {
		t.Skipf("fixture: %v", err)
	}
	if err := p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_s_'||left(gen_random_uuid()::text,8),'x','admin','active') RETURNING id`).Scan(&sid); err != nil {
		t.Skipf("fixture: %v", err)
	}
	var err error
	tid, err = CreateTicket(ctx, p, uid, "general", "concurrency probe", "help")
	if err != nil {
		t.Skipf("ticket fixture: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = StaffTicketReply(ctx, p, tid, sid, "answer")
		}(i)
	}
	wg.Wait()
	okCount := 0
	for _, e := range errs {
		if e == nil {
			okCount++
		}
	}
	if okCount == 0 {
		t.Fatalf("U-15: both concurrent replies failed: %v / %v", errs[0], errs[1])
	}
	var status string
	if err := p.QueryRow(ctx, `SELECT status FROM tickets WHERE id=$1`, tid).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "answered" && status != "waiting_user" && status != "open" {
		t.Fatalf("U-15: unexpected status after serialized replies: %q", status)
	}
	var msgs int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_messages WHERE ticket_id=$1 AND is_staff=true`, tid).Scan(&msgs); err != nil {
		t.Fatal(err)
	}
	if msgs != okCount {
		t.Fatalf("U-15: %d staff messages but %d succeeded replies", msgs, okCount)
	}
	var audits int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM audit_log WHERE action='ticket.staff_reply' AND target='tickets:'||$1::text`, tid).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != okCount {
		t.Fatalf("U-17: %d audits for %d replies", audits, okCount)
	}
}

func TestFixme4U16ClaimExcludesSecondOperator(t *testing.T) {
	p := ticketPool(t)
	ctx := context.Background()
	var uid, s1, s2, tid pgtype.UUID
	_ = p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_c_'||left(gen_random_uuid()::text,8),'x','customer','active') RETURNING id`).Scan(&uid)
	_ = p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_a_'||left(gen_random_uuid()::text,8),'x','admin','active') RETURNING id`).Scan(&s1)
	_ = p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_b_'||left(gen_random_uuid()::text,8),'x','admin','active') RETURNING id`).Scan(&s2)
	var err error
	tid, err = CreateTicket(ctx, p, uid, "general", "claim probe", "help")
	if err != nil {
		t.Skipf("ticket fixture: %v", err)
	}
	w1, e1 := ClaimTicket(ctx, p, tid, s1)
	w2, e2 := ClaimTicket(ctx, p, tid, s2)
	if e1 != nil || e2 != nil {
		t.Fatalf("claim errors: %v / %v", e1, e2)
	}
	if w1 == w2 {
		t.Fatalf("U-16: exactly one operator must win the claim (got %v/%v)", w1, w2)
	}
}

func TestFixme4U18ReadState(t *testing.T) {
	p := ticketPool(t)
	ctx := context.Background()
	var uid, sid, tid pgtype.UUID
	_ = p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_r_'||left(gen_random_uuid()::text,8),'x','customer','active') RETURNING id`).Scan(&uid)
	_ = p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ('tk_d_'||left(gen_random_uuid()::text,8),'x','admin','active') RETURNING id`).Scan(&sid)
	tid, err := CreateTicket(ctx, p, uid, "general", "read probe", "help")
	if err != nil {
		t.Skipf("ticket fixture: %v", err)
	}
	before, err := UnreadTicketsForStaff(ctx, p, sid)
	if err != nil {
		t.Fatal(err)
	}
	MarkTicketRead(ctx, p, tid, sid)
	after, err := UnreadTicketsForStaff(ctx, p, sid)
	if err != nil {
		t.Fatal(err)
	}
	if after != before-1 {
		t.Fatalf("U-18: unread %d -> %d, want decrement", before, after)
	}
}
