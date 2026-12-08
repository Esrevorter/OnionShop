package server

import (
	"context"
	"log"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Reputation tiers are COMPUTED from settled (released) order value: spend for
// buyers, settled sales for vendors. No stored counters that could drift.
type TierInfo struct {
	Name        string
	Level       int
	TotalPico   int64
	NextName    string
	NextAtPico  int64
	ProgressPct int64
	HasNext     bool
}

var tierSteps = []struct {
	Name string
	Pico int64
}{
	{"Newcomer", 0},
	{"Bronze", 250000000000},
	{"Silver", 1000000000000},
	{"Gold", 5000000000000},
	{"Platinum", 25000000000000},
	{"Diamond", 100000000000000},
}

func tierFor(total int64) TierInfo {
	ti := TierInfo{Name: tierSteps[0].Name, TotalPico: total}
	for i, s := range tierSteps {
		if total >= s.Pico {
			ti.Name, ti.Level = s.Name, i
			if i+1 < len(tierSteps) {
				nx := tierSteps[i+1]
				ti.NextName, ti.NextAtPico, ti.HasNext = nx.Name, nx.Pico, true
				if span := nx.Pico - s.Pico; span > 0 {
					pct := (total - s.Pico) * 100 / span
					if pct < 0 {
						pct = 0
					}
					if pct > 100 {
						pct = 100
					}
					ti.ProgressPct = pct
				}
			}
		}
	}
	return ti
}

func BuyerTierForUser(ctx context.Context, pool *pgxpool.Pool, userID pgtype.UUID) TierInfo {
	var total int64
	if serr := pool.QueryRow(ctx, `SELECT COALESCE(SUM(xmr_amount_piconero),0) FROM orders WHERE customer_id=$1 AND status='released'`, userID).Scan(&total); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	return tierFor(total)
}

func VendorTierForVendor(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) TierInfo {
	var total int64
	if serr := pool.QueryRow(ctx, `SELECT COALESCE(SUM(xmr_amount_piconero),0) FROM orders WHERE vendor_id=$1 AND status='released'`, vendorID).Scan(&total); serr != nil {
		log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
	}
	return tierFor(total)
}

// VendorRating tolerates historical reviews-table shapes; unknown shape yields
// "no ratings yet" rather than erroring the page.
func VendorRating(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) (float64, int64) {
	var avg float64
	var n int64
	err := pool.QueryRow(ctx, `SELECT COALESCE(AVG(r.rating),0), COUNT(*)
		FROM reviews r
		JOIN order_items oi ON oi.id = r.order_item_id
		JOIN orders o       ON o.id = oi.order_id
		WHERE o.vendor_id = $1 AND o.status = 'released'`, vendorID).Scan(&avg, &n)
	if err != nil {
		return 0, 0
	}
	return avg, n
}

func fmtStars(avg float64) string {
	full := int(avg + 0.5)
	if full < 0 {
		full = 0
	}
	if full > 5 {
		full = 5
	}
	out := ""
	for i := 0; i < 5; i++ {
		if i < full {
			out += "★"
		} else {
			out += "☆"
		}
	}
	return out
}

// DecorateProducts fills vendor reputation on a product slice, caching per
// vendor so a 24-card grid costs at most one rating+tier query per shop.
func DecorateProducts(ctx context.Context, pool *pgxpool.Pool, prods []StorefrontProduct) {
	if pool == nil {
		return
	}
	type rep struct {
		avg   float64
		n     int64
		tier  TierInfo
		stars string
	}
	cache := map[string]rep{}
	for i := range prods {
		key := uuidString(prods[i].VendorID)
		r, ok := cache[key]
		if !ok {
			r.avg, r.n = VendorRating(ctx, pool, prods[i].VendorID)
			r.tier = VendorTierForVendor(ctx, pool, prods[i].VendorID)
			r.stars = fmtStars(r.avg)
			cache[key] = r
		}
		prods[i].VendorRating, prods[i].VendorRatingCount = r.avg, r.n
		prods[i].VendorStars = r.stars
		prods[i].VendorTierName, prods[i].VendorTierLevel = r.tier.Name, r.tier.Level
	}
}
