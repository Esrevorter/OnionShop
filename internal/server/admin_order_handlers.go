package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminOrderRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/orders", a.handleAdminOrders)
	r.With(admin).Post("/admin/orders/{id}/cancel", a.handleAdminForceCancel)
	r.With(admin).Post("/admin/orders/{id}/reconcile-refund", a.handleAdminReconcileRefund)
}

type AdminOrderRow struct {
	IDStr       string
	Customer    string
	Vendor      string
	TotalUSD    int64
	Status      string
	CreatedAt   string
	PaymentFlag string
	RefundTx    string
}

func (a *App) handleAdminOrders(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Orders []AdminOrderRow
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `
		SELECT o.id, u.username, v.shop_name, o.total_usd_cents, o.status, COALESCE(o.payment_flag,''), COALESCE(o.refund_tx,''), o.created_at
		FROM orders o
		JOIN users u ON u.id = o.customer_id
		JOIN vendors v ON v.id = o.vendor_id
		ORDER BY o.created_at DESC LIMIT 500`)
	if err != nil {
		log.Printf("server: admin orders list failed: %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var o AdminOrderRow
			var id interface{}
			var created interface{}
			if err := rows.Scan(&id, &o.Customer, &o.Vendor, &o.TotalUSD, &o.Status, &o.PaymentFlag, &o.RefundTx, &created); err == nil {
				o.IDStr = formatUUID(id)
				o.CreatedAt = formatTime(created)
				data.Orders = append(data.Orders, o)
			}
		}
	}
	a.renderAs(w, "admin_orders", http.StatusOK, data)
}

func (a *App) handleAdminForceCancel(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
		return
	}
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var current string
	if err := pool.QueryRow(r.Context(), `SELECT status FROM orders WHERE id=$1`, id).Scan(&current); err != nil {
		http.NotFound(w, r)
		return
	}
	action := "order.force_cancel"
	// Escrowed money must go back to the buyer, not vanish into a cancelled row.
	if current == "in_escrow" || current == "shipped" || current == "disputed" {
		if err := refundOrder(r.Context(), pool, NewMoneroProvider(), id); err != nil {
			log.Printf("server: force cancel refund failed for order %s: %v", uuidString(id), err)
			writeGenericError(w)
			return
		}
		if _, err := pool.Exec(r.Context(), `UPDATE orders SET status='refunded', cancelled_at=now(), updated_at=now() WHERE id=$1 AND status=$2`, id, current); err != nil {
			writeGenericError(w)
			return
		}
		action = "order.force_refund"
	} else {
		next, err := Apply(EscrowState(current), EventCancelRequested)
		if err != nil {
			log.Printf("server: force cancel illegal transition: %v", err)
			http.Error(w, "order cannot be cancelled from current state", http.StatusBadRequest)
			return
		}
		if _, err := pool.Exec(r.Context(), `UPDATE orders SET status=$1, cancelled_at=now(), updated_at=now() , paid_at=CASE WHEN $1='in_escrow' THEN COALESCE(paid_at, now()) ELSE paid_at END WHERE id=$2`, string(next), id); err != nil {
			writeGenericError(w)
			return
		}
	}
	// details is jsonb: a bare string fails the insert, and discarding the
	// error hid it — every force-cancel was unaudited. Marshal, and log failures.
	details, _ := json.Marshal(map[string]string{"reason": "admin-initiated cancellation", "from": current})
	if _, err := pool.Exec(r.Context(), `
		INSERT INTO audit_log (actor_id, actor_kind, action, target, details)
		VALUES ($1,'user',$2,$3,$4)`, uid, action, "orders:"+id.String(), string(details)); err != nil {
		log.Printf("server: force-cancel audit append failed for order %s: %v", id.String(), err)
	}
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}

// handleAdminReconcileRefund resolves a refund_unknown latch. Two decisions:
//
//	settle      — wallet-truth-first: if the wallet already paid this refund,
//	              record the tx and post the durable effects. NEVER sends.
//	rebroadcast — only after the operator typed REBROADCAST, attesting they
//	              checked the wallet and nothing was sent. Clears the latch and
//	              reuses refundOrder (the single money path, which re-arms the
//	              latch on fresh ambiguity and never re-sends over refund_tx or
//	              ledger legs).
//
// A wallet lookup error fails closed: "cannot see the wallet" is not "nothing
// was sent". Typed confirm is the friction here (stronger intent than a
// captcha); CSRF + admin guard + honeypot still apply.
func (a *App) handleAdminReconcileRefund(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
		return
	}
	id := parseUUIDText(chi.URLParam(r, "id"))
	if !id.Valid {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	fail := func(msg string) {
		data := struct {
			AuthData
			Orders []AdminOrderRow
		}{AuthData: a.baseData(r)}
		data.Error = msg
		a.renderAs(w, "admin_orders", http.StatusUnprocessableEntity, data)
	}
	ctx := r.Context()
	var status, flag, prior, addr string
	var pico int64
	if err := pool.QueryRow(ctx, `SELECT status, COALESCE(payment_flag,''), COALESCE(refund_tx,''), COALESCE(refund_address,''), xmr_amount_piconero FROM orders WHERE id=$1`, id).Scan(&status, &flag, &prior, &addr, &pico); err != nil {
		http.NotFound(w, r)
		return
	}
	if flag != "refund_unknown" || prior != "" {
		fail("Nothing to reconcile: this order has no ambiguous refund latch.")
		return
	}
	if status != "in_escrow" {
		fail("Reconcile applies only to in-escrow orders with an ambiguous refund.")
		return
	}
	if addr == "" {
		fail("Order has no refund address; cannot reconcile.")
		return
	}
	provider := NewMoneroProvider()
	switch r.FormValue("decision") {
	case "settle":
		moneyCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		txh, found, err := provider.RefundTransfer(moneyCtx, addr, pico)
		if err != nil {
			log.Printf("server: reconcile wallet lookup failed for order %s: %v", uuidString(id), err)
			fail("Wallet lookup failed; nothing changed. Try again when the wallet RPC is reachable.")
			return
		}
		if !found {
			fail("No matching outgoing transfer in the wallet. Verify out-transfers yourself; use re-broadcast only after confirming nothing was sent.")
			return
		}
		if err := settleRefundBroadcast(ctx, pool, id, txh); err != nil {
			log.Printf("server: reconcile settle failed for order %s: %v", uuidString(id), err)
			fail("Settle failed; see server logs. The latch is unchanged.")
			return
		}
		details, _ := json.Marshal(map[string]string{"tx": txh, "source": "wallet"})
		if _, err := pool.Exec(ctx, `INSERT INTO audit_log (actor_id, actor_kind, action, target, details) VALUES ($1,'user','order.refund_reconciled',$2,$3)`, uid, "orders:"+id.String(), string(details)); err != nil {
			log.Printf("server: reconcile audit append failed for order %s: %v", uuidString(id), err)
		}
		alertf("info", "ops", "order %s ambiguous refund reconciled settle-only (tx %s; wallet out-transfer matched)", uuidString(id), txh)
	case "rebroadcast":
		if r.FormValue("confirm") != "REBROADCAST" {
			fail("Type REBROADCAST exactly to attest you checked the wallet and no refund was sent.")
			return
		}
		if _, err := pool.Exec(ctx, `UPDATE orders SET payment_flag=NULL, updated_at=now() WHERE id=$1 AND payment_flag='refund_unknown'`, id); err != nil {
			writeGenericError(w)
			return
		}
		if err := refundOrder(ctx, pool, provider, id); err != nil {
			log.Printf("server: operator re-broadcast failed for order %s: %v", uuidString(id), err)
			fail("Re-broadcast did not complete; see server logs. If the send was ambiguous again the latch is re-armed; otherwise the cron will retry.")
			return
		}
		tag, err := pool.Exec(ctx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status='in_escrow'`, id)
		if err != nil || tag.RowsAffected() != 1 {
			alertf("high", "ops", "order %s refund re-broadcast settled but status changed concurrently; RECONCILE", uuidString(id))
			fail("Refund settled but the order status changed concurrently; check the audit log.")
			return
		}
		details, _ := json.Marshal(map[string]string{"source": "operator-attested-not-sent"})
		if _, err := pool.Exec(ctx, `INSERT INTO audit_log (actor_id, actor_kind, action, target, details) VALUES ($1,'user','order.refund_rebroadcast',$2,$3)`, uid, "orders:"+id.String(), string(details)); err != nil {
			log.Printf("server: rebroadcast audit append failed for order %s: %v", uuidString(id), err)
		}
		alertf("info", "ops", "order %s refund re-broadcast by operator after wallet verification", uuidString(id))
	default:
		fail("Unknown reconcile decision.")
		return
	}
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}
