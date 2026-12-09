package server

import (
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

func (a *App) registerAdminAuditRoutes(r chi.Router) {
	r.With(a.RequireRole("mod", "admin")).Get("/admin/alerts", a.handleAdminAlerts)
	r.With(a.RequireRole("mod", "admin")).Post("/admin/alerts/{id}/ack", a.handleAdminAlertAck)
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/audit", a.handleAdminAudit)
}

type AuditRow struct {
	Actor     string
	ActorKind string
	Action    string
	Target    string
	Details   string
	CreatedAt string
}

func (a *App) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Entries []AuditRow
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `
		SELECT COALESCE(u.username,''), a.actor_kind, a.action, a.target, a.details::text, a.created_at
		FROM audit_log a LEFT JOIN users u ON u.id = a.actor_id
		ORDER BY a.created_at DESC LIMIT 500`)
	if err != nil {
		log.Printf("server: audit list failed: %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var e AuditRow
			var created interface{}
			if err := rows.Scan(&e.Actor, &e.ActorKind, &e.Action, &e.Target, &e.Details, &created); err == nil {
				e.CreatedAt = formatTime(created)
				data.Entries = append(data.Entries, e)
			}
		}
	}
	a.renderAs(w, "admin_audit", http.StatusOK, data)
}

func (a *App) handleAdminAlerts(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	data := struct {
		AuthData
		Alerts []map[string]any
	}{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `
		SELECT id, severity, kind, message, created_at, acked_at IS NOT NULL
		FROM operator_alerts ORDER BY created_at DESC LIMIT 200`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id int64
			var sev, kind, msg string
			var created time.Time
			var acked bool
			if rows.Scan(&id, &sev, &kind, &msg, &created, &acked) == nil {
				data.Alerts = append(data.Alerts, map[string]any{
					"ID": id, "Severity": sev, "Kind": kind, "Message": msg,
					"CreatedAt": created.Format("2006-01-02 15:04"), "Acked": acked})
			}
		}
	}
	a.renderAs(w, "admin_alerts", http.StatusOK, data)
}

func (a *App) handleAdminAlertAck(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.adminPool()
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/admin/alerts", http.StatusSeeOther)
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := pool.Exec(r.Context(), `UPDATE operator_alerts SET acked_by=$2, acked_at=now() WHERE id=$1 AND acked_at IS NULL`, id, uid); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/admin/alerts", http.StatusSeeOther)
}
