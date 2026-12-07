package server

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PublicReview is a written buyer review rendered on shop and listing pages.
// Reviewer identity is deliberately NOT carried: on an anonymous marketplace a
// review must not become a correlation handle back to the buyer's account.
type PublicReview struct {
	Rating       int64
	Stars        string
	Body         string
	ProductTitle string
	Date         string
}

const qVendorReviews = `SELECT r.rating, COALESCE(r.body,''), COALESCE(oi.product_title,''),
       COALESCE(r.updated_at, r.created_at)
FROM public.reviews r
JOIN public.order_items oi ON oi.id = r.order_item_id
JOIN public.orders o       ON o.id = oi.order_id
WHERE o.vendor_id = $1 AND o.status = 'released' AND COALESCE(r.body,'') <> ''
ORDER BY COALESCE(r.updated_at, r.created_at) DESC
LIMIT $2`

const qProductReviews = `SELECT r.rating, COALESCE(r.body,''), COALESCE(oi.product_title,''),
       COALESCE(r.updated_at, r.created_at)
FROM public.reviews r
JOIN public.order_items oi ON oi.id = r.order_item_id
JOIN public.orders o       ON o.id = oi.order_id
WHERE r.product_id = $1 AND o.status = 'released' AND COALESCE(r.body,'') <> ''
ORDER BY COALESCE(r.updated_at, r.created_at) DESC
LIMIT $2`

func scanPublicReviews(ctx context.Context, pool *pgxpool.Pool, sql string, id pgtype.UUID, limit int) []PublicReview {
	if pool == nil {
		return nil
	}
	rows, err := pool.Query(ctx, sql, id, int32(limit))
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []PublicReview{}
	for rows.Next() {
		var pr PublicReview
		var at time.Time
		if err := rows.Scan(&pr.Rating, &pr.Body, &pr.ProductTitle, &at); err != nil {
			continue
		}
		pr.Stars = fmtStars(float64(pr.Rating))
		pr.Date = at.UTC().Format("2006-01-02")
		out = append(out, pr)
	}
	return out
}

// VendorReviews lists written reviews for a shop (settled orders only).
func VendorReviews(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID, limit int) []PublicReview {
	if limit <= 0 {
		limit = 20
	}
	return scanPublicReviews(ctx, pool, qVendorReviews, vendorID, limit)
}

// ProductReviews lists written reviews for one listing (settled orders only).
func ProductReviews(ctx context.Context, pool *pgxpool.Pool, productID pgtype.UUID, limit int) []PublicReview {
	if limit <= 0 {
		limit = 10
	}
	return scanPublicReviews(ctx, pool, qProductReviews, productID, limit)
}
