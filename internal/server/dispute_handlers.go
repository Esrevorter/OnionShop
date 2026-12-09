package server

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DisputeRecord struct {
	ID         pgtype.UUID
	OrderID    pgtype.UUID
	OpenedBy   pgtype.UUID
	Reason     string
	Resolution *string
	ResolvedBy *pgtype.UUID
	ResolvedAt *time.Time
	CreatedAt  time.Time
}

type DisputeMessageRecord struct {
	ID        int64
	DisputeID pgtype.UUID
	AuthorID  pgtype.UUID
	Body      string
	CreatedAt time.Time
}

type DisputeStore interface {
	CreateDispute(ctx context.Context, orderID, openedBy pgtype.UUID, reason string) (*DisputeRecord, error)
	GetDispute(ctx context.Context, disputeID pgtype.UUID) (*DisputeRecord, error)
	ListDisputesByOrder(ctx context.Context, orderID pgtype.UUID) ([]DisputeRecord, error)
	AddDisputeMessage(ctx context.Context, disputeID, authorID pgtype.UUID, body string) error
	ListDisputeMessages(ctx context.Context, disputeID pgtype.UUID) ([]DisputeMessageRecord, error)
	ResolveDispute(ctx context.Context, disputeID, resolvedBy pgtype.UUID, resolution string) error
}

func (a *App) RegisterDisputeRoutes(r chi.Router, store DisputeStore) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	modOnly := a.RequireRole("mod", "admin")

	r.Method(http.MethodPost, "/orders/{id}/dispute", anyUser(http.HandlerFunc(a.handleOpenDispute)))
	r.Method(http.MethodGet, "/disputes/{id}", anyUser(http.HandlerFunc(a.handleViewDispute)))
	r.Method(http.MethodPost, "/disputes/{id}/messages", anyUser(http.HandlerFunc(a.handleAddDisputeMessage)))
	r.Method(http.MethodPost, "/disputes/{id}/resolve", modOnly(http.HandlerFunc(a.handleResolveDispute)))
}

func (a *App) handleOpenDispute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	orderIDStr := chi.URLParam(r, "id")
	reason := strings.TrimSpace(r.FormValue("reason"))
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil || reason == "" {
		writeGenericError(w)
		return
	}

	oid, ok := parseUUID(orderIDStr)
	if !ok {
		writeGenericError(w)
		return
	}

	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		var st string
		if pool.QueryRow(ctx, `SELECT status FROM orders WHERE id=$1`, oid).Scan(&st) == nil && st != "in_escrow" && st != "shipped" {
			writeGenericError(w)
			return
		}
	}
	if ds, ok := a.vendor.(DisputeStore); ok {
		_, err := ds.CreateDispute(ctx, oid, *uid, reason)
		if err != nil {
			writeGenericError(w)
			return
		}
	} else {
		writeGenericError(w)
		return
	}

	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if _, err := pool.Exec(ctx, `UPDATE orders SET status='disputed', updated_at=now() WHERE id=$1 AND status IN ('in_escrow','shipped')`, oid); err != nil {
			log.Printf("server: order state write failed: %v", err)
		}
		_ = notifyOrderEvent(ctx, pool, oid, "disputed", reason)
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *App) handleViewDispute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	did, ok := parseUUID(chi.URLParam(r, "id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	ds, ok := a.vendor.(DisputeStore)
	if !ok {
		writeGenericError(w)
		return
	}
	d, err := ds.GetDispute(ctx, did)
	if err != nil || d == nil {
		http.NotFound(w, r)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	var cid, vuid pgtype.UUID
	var ostatus string
	_ = pool.QueryRow(ctx, `SELECT o.customer_id, v.user_id, o.status FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`, d.OrderID).Scan(&cid, &vuid, &ostatus)
	role := CurrentRole(ctx, a.sm)
	staff := role == "mod" || role == "admin"
	if !staff && uuidString(*uid) != uuidString(d.OpenedBy) && uuidString(*uid) != uuidString(cid) && uuidString(*uid) != uuidString(vuid) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	type dview struct {
		IDStr, OrderIDStr, Reason, Resolution, CreatedAt, OrderStatus string
		Resolved                                                      bool
	}
	type mview struct{ Body, CreatedAt string }
	data := struct {
		AuthData
		D          dview
		Ms         []mview
		CanResolve bool
	}{AuthData: a.baseData(r)}
	data.D = dview{IDStr: uuidString(d.ID), OrderIDStr: uuidString(d.OrderID), Reason: d.Reason,
		CreatedAt: d.CreatedAt.UTC().Format("2006-01-02 15:04"), OrderStatus: ostatus, Resolved: d.Resolution != nil}
	if d.Resolution != nil {
		data.D.Resolution = *d.Resolution
	}
	msgs, _ := ds.ListDisputeMessages(ctx, did)
	for _, m := range msgs {
		data.Ms = append(data.Ms, mview{Body: m.Body, CreatedAt: m.CreatedAt.UTC().Format("2006-01-02 15:04")})
	}
	data.CanResolve = staff && !data.D.Resolved
	a.renderAs(w, "dispute_detail", http.StatusOK, data)
}

func (a *App) handleAddDisputeMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	disputeIDStr := chi.URLParam(r, "id")
	body := strings.TrimSpace(r.FormValue("body"))
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil || body == "" || len(body) > 8000 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	did, ok := parseUUID(disputeIDStr)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	ds, ok := a.vendor.(DisputeStore)
	if !ok {
		writeGenericError(w)
		return
	}
	if err := ds.AddDisputeMessage(ctx, did, *uid, body); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)
}

func (a *App) handleResolveDispute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = r.ParseForm()
	resolution := r.FormValue("resolution")
	uid := currentUserUUID(ctx, a.sm)
	if uid == nil || (resolution != "released" && resolution != "refunded") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	did, ok := parseUUID(chi.URLParam(r, "id"))
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ds, ok := a.vendor.(DisputeStore)
	if !ok {
		writeGenericError(w)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	var oid, vid pgtype.UUID
	var pico int64
	var ostatus, ores string
	if err := pool.QueryRow(ctx, `SELECT o.id, o.vendor_id, o.xmr_amount_piconero, o.status, COALESCE(d.resolution,'') FROM disputes d JOIN orders o ON o.id=d.order_id WHERE d.id=$1`, did).Scan(&oid, &vid, &pico, &ostatus, &ores); err != nil {
		http.NotFound(w, r)
		return
	}
	// N-03: refuse duplicate resolution and terminal orders BEFORE any money moves.
	if ores != "" {
		http.Error(w, "dispute already resolved", http.StatusConflict)
		return
	}
	if ostatus != "in_escrow" && ostatus != "shipped" && ostatus != "disputed" {
		http.Error(w, "order is not in a settleable state", http.StatusConflict)
		return
	}
	// Settle the money BEFORE recording the resolution: notifyOrderEvent only
	// writes messages, so a "released" decision previously paid the vendor nothing.
	if resolution == "refunded" {
		if err := refundOrder(ctx, pool, NewMoneroProvider(), oid); err != nil {
			log.Printf("server: dispute refund failed for order %s: %v", uuidString(oid), err)
			writeGenericError(w)
			return
		}
		if tag, err := pool.Exec(ctx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status IN ('in_escrow','shipped','disputed')`, oid); err != nil {
			writeGenericError(w)
			return
		} else if tag.RowsAffected() != 1 {
			alertf("high", "ops", "dispute refund settled but order %s state changed concurrently; RECONCILE", uuidString(oid))
		}
	} else {
		if err := PostEscrowRelease(ctx, pool, vid, oid, pico); err != nil {
			log.Printf("server: dispute release ledger failed for order %s: %v", uuidString(oid), err)
			writeGenericError(w)
			return
		}
		if tag, err := pool.Exec(ctx, `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1 AND status IN ('in_escrow','shipped','disputed')`, oid); err != nil {
			writeGenericError(w)
			return
		} else if tag.RowsAffected() != 1 {
			alertf("high", "ops", "dispute release settled but order %s state changed concurrently; RECONCILE", uuidString(oid))
		}
		_ = notifyOrderEvent(ctx, pool, oid, "released", "Dispute resolved in the vendor's favour.")
	}
	var rerr error
	for attempt := 0; attempt < 3; attempt++ {
		if rerr = ds.ResolveDispute(ctx, did, *uid, resolution); rerr == nil {
			break
		}
	}
	if rerr != nil {
		alertf("high", "ops", "dispute %s money settled but resolution record failed; RECONCILE: %v", uuidString(did), rerr)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if a.auth != nil {
		_ = a.auth.AuditAppend(ctx, *uid, "user", "dispute.resolve", "disputes:"+uuidString(did), `{"resolution":"`+resolution+`"}`)
	}
	http.Redirect(w, r, "/disputes/"+uuidString(did), http.StatusSeeOther)
}
