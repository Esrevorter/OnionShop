package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (a *App) registerVendorPayoutRoutes(r chi.Router) {
	vendor := a.RequireRole("vendor")
	r.Method(http.MethodGet, "/vendor/payout-address", vendor(http.HandlerFunc(a.handleVendorPayoutForm)))
	r.Method(http.MethodPost, "/vendor/payout-address", vendor(http.HandlerFunc(a.handleVendorPayoutCommit)))
}

func pgpEncryptTo(pub, plain string) (string, error) {
	kr, err := openpgp.ReadArmoredKeyRing(strings.NewReader(pub))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	aw, err := armor.Encode(&buf, "PGP MESSAGE", nil)
	if err != nil {
		return "", err
	}
	w, err := openpgp.Encrypt(aw, kr, nil, nil, nil)
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(w, plain); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	if err := aw.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

type payoutPageData struct {
	AuthData
	Addresses      []string
	Error          string
	Challenge      string
	PendingAddress string
}

func (a *App) payoutData(r *http.Request, pool *pgxpool.Pool, vendorID interface{}) payoutPageData {
	data := payoutPageData{AuthData: a.baseData(r)}
	rows, err := pool.Query(r.Context(), `SELECT address FROM vendor_payout_addresses WHERE vendor_id=$1 AND revoked_at IS NULL ORDER BY committed_at DESC`, vendorID)
	if err == nil {
		for rows.Next() {
			var addr string
			if rows.Scan(&addr) == nil {
				data.Addresses = append(data.Addresses, addr)
			}
		}
		rows.Close()
	}
	var addr, plain string
	if err := pool.QueryRow(r.Context(), `SELECT address, plain FROM payout_challenges WHERE vendor_id=$1 AND expires_at > now()`, vendorID).Scan(&addr, &plain); err == nil {
		data.PendingAddress = addr
		var pub string
		if serr := pool.QueryRow(r.Context(), `SELECT COALESCE(u.pgp_public_key,'') FROM users u JOIN vendors v ON v.user_id=u.id WHERE v.id=$1`, vendorID).Scan(&pub); serr != nil {
			log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
		}
		if pub != "" {
			if arm, err := pgpEncryptTo(pub, plain); err == nil {
				data.Challenge = arm
			}
		}
	}
	return data
}

func (a *App) handleVendorPayoutForm(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vrow, err := a.vendorRow(r.Context(), uid)
	if err != nil {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	a.renderAs(w, "vendor_payout_address", http.StatusOK, a.payoutData(r, pool, vrow.ID))
}

func (a *App) handleVendorPayoutCommit(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	uid, ok := a.currentUUID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vrow, err := a.vendorRow(r.Context(), uid)
	if err != nil {
		http.Redirect(w, r, "/vendor/fee", http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	if resp := strings.TrimSpace(r.FormValue("pgp_response")); resp != "" {
		var addr, plain string
		if err := pool.QueryRow(ctx, `SELECT address, plain FROM payout_challenges WHERE vendor_id=$1 AND expires_at > now()`, vrow.ID).Scan(&addr, &plain); err != nil || resp != plain {
			data := a.payoutData(r, pool, vrow.ID)
			data.Error = "Decrypted value does not match the active challenge."
			a.renderAs(w, "vendor_payout_address", http.StatusOK, data)
			return
		}
		if _, werr := pool.Exec(ctx, `INSERT INTO vendor_payout_addresses (vendor_id, address, pgp_signature, verified)
			VALUES ($1,$2,'decrypt-challenge',true)
			ON CONFLICT (vendor_id, address) DO UPDATE SET verified=true, revoked_at=NULL`, vrow.ID, addr); werr != nil {
			alertf("high", "ops", "write failed: %v", werr)
		}
		if _, serr := pool.Exec(ctx, `DELETE FROM payout_challenges WHERE vendor_id=$1`, vrow.ID); serr != nil {
			alertf("high", "ops", "overpay write failed: %v", sanitizedErr(serr))
		}
		http.Redirect(w, r, "/vendor/payout-address", http.StatusSeeOther)
		return
	}
	address := strings.TrimSpace(r.FormValue("address"))
	var pub string
	if serr := pool.QueryRow(ctx, `SELECT COALESCE(pgp_public_key,'') FROM users WHERE id=$1`, uid).Scan(&pub); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	if address == "" || pub == "" {
		data := a.payoutData(r, pool, vrow.ID)
		data.Error = "A Monero address and an enrolled PGP key are required."
		a.renderAs(w, "vendor_payout_address", http.StatusOK, data)
		return
	}
	nonce := make([]byte, 16)
	if _, nerr := rand.Read(nonce); nerr != nil {
		data := a.payoutData(r, pool, vrow.ID)
		data.Error = "Could not generate a challenge right now; please try again."
		a.renderAs(w, "vendor_payout_address", http.StatusOK, data)
		return
	}
	plain := "ONIONSHOP-PAYOUT:" + address + ":" + hex.EncodeToString(nonce)
	if _, serr := pool.Exec(ctx, `INSERT INTO payout_challenges (vendor_id, address, plain) VALUES ($1,$2,$3)
		ON CONFLICT (vendor_id) DO UPDATE SET address=EXCLUDED.address, plain=EXCLUDED.plain, created_at=now(), expires_at=now() + interval '10 minutes'`,
		vrow.ID, address, plain); serr != nil {
		alertf("high", "ops", "overpay write failed: %v", sanitizedErr(serr))
	}
	http.Redirect(w, r, "/vendor/payout-address", http.StatusSeeOther)
}
