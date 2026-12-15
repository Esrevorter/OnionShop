package server

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// U-47: the admin console is grouped into four hubs. Each hub is a real
// landing page (card grid with descriptions and live status chips) AND a nav
// dropdown. Hubs are navigation only — every underlying page keeps its own
// RequireRole("admin") guard; nothing here relaxes a money-path or role check.
func (a *App) registerAdminHubRoutes(r chi.Router) {
	admin := a.RequireRole("admin")
	r.With(admin).Get("/admin/finance", a.handleAdminHubFinance)
	r.With(admin).Get("/admin/security", a.handleAdminHubSecurity)
	r.With(admin).Get("/admin/operations", a.handleAdminHubOperations)
	r.With(admin).Get("/admin/support", a.handleAdminHubSupport)
}

func (a *App) handleAdminHubFinance(w http.ResponseWriter, r *http.Request) {
	finData := struct {
		AuthData
		WithdrawalsHeld int64
	}{AuthData: a.baseData(r)}
	if fp, fok := a.adminPool(); fok {
		if err := fp.QueryRow(r.Context(), `SELECT count(*) FROM withdrawals WHERE velocity_hold_at IS NOT NULL AND velocity_acked_at IS NULL`).Scan(&finData.WithdrawalsHeld); err != nil {
			log.Printf("server: finance hub held count failed: %v", sanitizedErr(err))
		}
	}
	a.renderAs(w, "admin_finance", http.StatusOK, finData)
}

func (a *App) handleAdminHubSecurity(w http.ResponseWriter, r *http.Request) {
	a.render(w, "admin_security", http.StatusOK, a.baseData(r))
}

func (a *App) handleAdminHubOperations(w http.ResponseWriter, r *http.Request) {
	a.render(w, "admin_operations", http.StatusOK, a.baseData(r))
}

func (a *App) handleAdminHubSupport(w http.ResponseWriter, r *http.Request) {
	a.render(w, "admin_support", http.StatusOK, a.baseData(r))
}
