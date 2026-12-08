package server

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/go-chi/chi/v5"
)

const (
	defaultListSize  = 24
	maxListSize      = 100
	catalogPageLimit = 20
)

type CatalogData struct {
	AuthData
	Categories        []CategoryRecord
	Products          []StorefrontProduct
	Product           *StorefrontProduct
	TopVendors        []TopVendorRow
	ShopName          string
	Vendor            *VendorRecord
	Query             string
	CategoryName      string
	Total             int64
	Limit             int
	Offset            int
	PrevOffset        int
	NextOffset        int
	ShopHandle        string
	ShipsFrom         string
	ShippingFromCents int64
	ShopTier          TierInfo
	ShopRating        float64
	ShopRatingCount   int64
	ShopStars         string
	ShopReviews       []PublicReview
	ProductReviews    []PublicReview
}

func (a *App) catalogBase(r *http.Request) *CatalogData {
	d := &CatalogData{AuthData: a.baseData(r)}
	if pv := a.sm.GetString(r.Context(), phraseKey); pv != "" {
		d.PersonalPhrase = pv
	}
	return d
}

func (a *App) renderCatalog(w http.ResponseWriter, r *http.Request, name string, code int, data *CatalogData) {
	tpl := a.templates[name]
	if tpl == nil {
		a.handleHome(w, r)
		return
	}
	a.renderAs(w, name, code, data)
}

func listLimit(r *http.Request) int {
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > maxListSize {
				return maxListSize
			}
			return n
		}
	}
	return defaultListSize
}

func (d *CatalogData) paginationData() {
	d.PrevOffset = d.Offset - d.Limit
	if d.PrevOffset < 0 {
		d.PrevOffset = 0
	}
	d.NextOffset = d.Offset + d.Limit
}

func listOffset(r *http.Request) int {
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func (a *App) registerCatalogRoutes(r chi.Router) {
	if a.vendor == nil {
		return
	}
	r.Get("/", a.handleCatalogHome)
	r.Get("/search", a.handleSearch)
	r.Get("/category/{slug}", a.handleCategory)
	r.Get("/product/{id}", a.handleProductPage)
	r.Get("/u/{handle}", a.handleShopPage)
}

func (a *App) handleCatalogHome(w http.ResponseWriter, r *http.Request) {
	if a.vendor == nil {
		a.handleHome(w, r)
		return
	}
	ctx := r.Context()
	data := a.catalogBase(r)
	cats, err := a.vendor.CatalogListCategories(ctx)
	if err != nil {
		log.Printf("server: catalog categories failed: %v", err)
		writeGenericError(w)
		return
	}
	prods, err := a.vendor.CatalogListProducts(ctx, -1, "", listLimit(r), 0)
	if err != nil {
		log.Printf("server: catalog listing failed: %v", err)
		writeGenericError(w)
		return
	}
	top, err := a.vendor.CatalogListTopVendors(ctx, DefaultLeaderboardSize)
	if err != nil {
		log.Printf("server: top vendors read failed (non-fatal): %v", err)
	}
	data.Categories, data.Products, data.TopVendors = cats, prods, top
	data.Limit, data.Offset = listLimit(r), 0
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		DecorateProducts(r.Context(), pool, data.Products)
	}
	a.renderCatalog(w, r, "catalog_home", http.StatusOK, data)
}

func (a *App) handleSearch(w http.ResponseWriter, r *http.Request) {
	if a.vendor == nil {
		a.handleHome(w, r)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	data := a.catalogBase(r)
	data.Query = q
	data.Limit, data.Offset = listLimit(r), listOffset(r)
	if q == "" {
		a.renderCatalog(w, r, "search", http.StatusOK, data)
		return
	}
	prods, err := a.vendor.CatalogListProducts(r.Context(), -1, q, data.Limit, data.Offset)
	if err != nil {
		log.Printf("server: catalog search failed: %v", err)
		writeGenericError(w)
		return
	}
	total, err := a.vendor.CatalogCountProducts(r.Context(), -1, q)
	if err != nil {
		log.Printf("server: catalog count failed: %v", err)
		writeGenericError(w)
		return
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		DecorateProducts(r.Context(), pool, data.Products)
	}
	data.Products, data.Total = prods, total
	a.renderCatalog(w, r, "search", http.StatusOK, data)
}

func (a *App) handleCategory(w http.ResponseWriter, r *http.Request) {
	if a.vendor == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	slug := chi.URLParam(r, "slug")
	cats, err := a.vendor.CatalogListCategories(ctx)
	if err != nil {
		log.Printf("server: category resolve failed: %v", err)
		writeGenericError(w)
		return
	}
	var catID int64
	found := false
	for _, c := range cats {
		if c.Slug == slug {
			catID, found = c.ID, true
			break
		}
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	limit, offset := listLimit(r), listOffset(r)
	prods, err := a.vendor.CatalogListProducts(ctx, catID, "", limit, offset)
	if err != nil {
		log.Printf("server: category listing failed: %v", err)
		writeGenericError(w)
		return
	}
	total, err := a.vendor.CatalogCountProducts(ctx, catID, "")
	if err != nil {
		log.Printf("server: category count failed: %v", err)
		writeGenericError(w)
		return
	}
	data := a.catalogBase(r)
	data.Categories = cats
	data.Products = prods
	data.CategoryName = slug
	data.Limit, data.Offset, data.Total = limit, offset, total
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		DecorateProducts(r.Context(), pool, data.Products)
	}
	a.renderCatalog(w, r, "category", http.StatusOK, data)
}

func (a *App) handleProductPage(w http.ResponseWriter, r *http.Request) {
	if a.vendor == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := parseUUID(chi.URLParam(r, "id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, err := a.vendor.CatalogGetProduct(r.Context(), id)
	if err != nil {
		if errorsIsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		log.Printf("server: product fetch failed: %v", err)
		writeGenericError(w)
		return
	}
	if p.Status != "active" {
		http.NotFound(w, r)
		return
	}
	data := a.catalogBase(r)
	data.Product = p
	data.ShopName = p.ShopName
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		IncrementSiteStat(r.Context(), pool, p.VendorID, "product_views")
		var sf string
		if serr := pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE id=$1`, p.VendorID).Scan(&sf); serr != nil {
			log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
		}
		data.ShipsFrom = sf
		var mc int64
		if serr := pool.QueryRow(r.Context(), `SELECT COALESCE(MIN(price_usd_cents),0) FROM shipping_options WHERE vendor_id=$1 AND active`, p.VendorID).Scan(&mc); serr != nil {
			log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
		}
		data.ShippingFromCents = mc
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		data.ProductReviews = ProductReviews(r.Context(), pool, p.ID, 10)
		data.ShopTier = VendorTierForVendor(r.Context(), pool, p.VendorID)
		data.ShopRating, data.ShopRatingCount = VendorRating(r.Context(), pool, p.VendorID)
		data.ShopStars = fmtStars(data.ShopRating)
	}
	a.renderCatalog(w, r, "product", http.StatusOK, data)
}

// handleShopPage serves /u/{handle}. It populates ShopHandle (the message
// form's action target) and mints a CAPTCHA bound to messagePurpose, because
// the embedded "message vendor" form requires friction on POST. Without the
// challenge here the form would demand verification with none shown.
func (a *App) handleShopPage(w http.ResponseWriter, r *http.Request) {
	if a.vendor == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	handle := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "handle")))
	v, err := a.vendor.CatalogGetVendorByUsername(ctx, handle)
	if err != nil {
		if errorsIsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		log.Printf("server: shop resolve failed: %v", err)
		writeGenericError(w)
		return
	}
	if v == nil || !v.Approved {
		http.NotFound(w, r)
		return
	}
	prods, err := a.vendor.CatalogListProducts(ctx, -1, "", maxListSize, 0)
	if err != nil {
		log.Printf("server: shop products failed: %v", err)
		writeGenericError(w)
		return
	}
	own := make([]StorefrontProduct, 0, len(prods))
	for _, p := range prods {
		if uuidString(p.VendorID) == uuidString(v.ID) {
			own = append(own, p)
		}
	}
	data := a.catalogBase(r)
	data.Vendor = v
	data.ShopName = v.ShopName
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		IncrementSiteStat(r.Context(), pool, v.ID, "shop_views")
		var sf string
		if serr := pool.QueryRow(r.Context(), `SELECT ships_from FROM vendors WHERE id=$1`, v.ID).Scan(&sf); serr != nil {
			log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
		}
		data.ShipsFrom = sf
		var mc int64
		if serr := pool.QueryRow(r.Context(), `SELECT COALESCE(MIN(price_usd_cents),0) FROM shipping_options WHERE vendor_id=$1 AND active`, v.ID).Scan(&mc); serr != nil {
			log.Printf("server: fail-soft lookup failed: %v", sanitizedErr(serr))
		}
		data.ShippingFromCents = mc
	}
	data.ShopHandle = handle
	data.Products = own
	if data.Captcha = a.newChallenge(w, r, messagePurpose); data.Captcha == nil {
		return
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		data.ShopTier = VendorTierForVendor(r.Context(), pool, v.ID)
		data.ShopRating, data.ShopRatingCount = VendorRating(r.Context(), pool, v.ID)
		data.ShopStars = fmtStars(data.ShopRating)
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		DecorateProducts(r.Context(), pool, data.Products)
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		data.ShopReviews = VendorReviews(r.Context(), pool, v.ID, 20)
	}
	a.renderCatalog(w, r, "shop", http.StatusOK, data)
}

func errorsIsNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), ErrNotFound.Error())
}

var _ = catalogPageLimit
