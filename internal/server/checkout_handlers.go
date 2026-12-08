package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CartData represents the cart page payload.
type CartData struct {
	AuthData
	Cart         Cart
	TotalSat     int64
	VendorGroups []CheckoutVendorGroup
}

// CheckoutShippingOption is a display-safe view of a vendor shipping option.
type CheckoutShippingOption struct {
	IDStr         string
	Title         string
	Eta           string
	PriceUSDCents int64
}

// CheckoutVendorGroup groups one vendor's cart items plus its shipping choices.
type CheckoutVendorGroup struct {
	VendorID   string
	ShopName   string
	ShopHandle string
	Items      []CartItem
	ItemsTotal int64
	Options    []CheckoutShippingOption
}

// ShippingChoice is the validated per-vendor selection made at checkout.
type ShippingChoice struct {
	OptionID pgtype.UUID
	Cents    int64
}

// CheckoutData represents the checkout page payload.
type CheckoutData struct {
	AuthData
	Cart                 Cart
	TotalSat             int64
	VendorGroups         []CheckoutVendorGroup
	DeliveryInstructions string
	OrderPlaced          bool
}

func (a *App) registerCheckoutRoutes(r chi.Router) {
	anyUser := a.RequireRole("customer", "vendor", "mod", "admin")
	r.Method(http.MethodGet, "/cart", anyUser(http.HandlerFunc(a.handleCartGet)))
	r.Method(http.MethodPost, "/cart/action", anyUser(http.HandlerFunc(a.handleCartAction)))
	r.Method(http.MethodGet, "/checkout", anyUser(http.HandlerFunc(a.handleCheckoutGet)))
	r.Method(http.MethodPost, "/checkout", anyUser(http.HandlerFunc(a.handleCheckoutSubmit)))
}

func (a *App) handleCartGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	cart, err := GetCart(ctx, a.deps.RDB, uid)
	if err != nil {
		log.Printf("server: get cart failed: %v", err)
		writeGenericError(w)
		return
	}
	var total int64
	groupsMap := map[string]*CheckoutVendorGroup{}
	for _, item := range cart {
		line := item.PriceUSDCents * int64(item.Qty)
		total += line
		g, exists := groupsMap[item.VendorID]
		if !exists {
			g = &CheckoutVendorGroup{VendorID: item.VendorID}
			groupsMap[item.VendorID] = g
		}
		g.Items = append(g.Items, item)
		g.ItemsTotal += line
	}
	groups := make([]CheckoutVendorGroup, 0, len(groupsMap))
	for _, g := range groupsMap {
		if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
			if vuid, ok := parseUUID(g.VendorID); ok {
				if opts, err := ShippingListActiveByVendor(ctx, pool, vuid); err == nil {
					for _, o := range opts {
						g.Options = append(g.Options, CheckoutShippingOption{
							IDStr: uuidString(o.ID), Title: o.Title, Eta: o.Eta, PriceUSDCents: o.PriceUSDCents,
						})
					}
				}
			}
		}
		groups = append(groups, *g)
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		for i := range groups {
			if vuid, ok := parseUUID(groups[i].VendorID); ok {
				groups[i].ShopName, groups[i].ShopHandle = vendorShopInfo(ctx, pool, vuid)
			}
		}
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].VendorID < groups[j].VendorID })
	a.renderAs(w, "cart", http.StatusOK, CartData{AuthData: a.baseData(r), Cart: cart, TotalSat: total, VendorGroups: groups})
}

func (a *App) handleCartAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/cart", http.StatusSeeOther)
		return
	}
	action := r.FormValue("action")
	productID := r.FormValue("product_id")
	cart, err := GetCart(ctx, a.deps.RDB, uid)
	if err != nil {
		log.Printf("server: get cart for action failed: %v", err)
		writeGenericError(w)
		return
	}
	if action == "remove" {
		delete(cart, productID)
	} else if action == "update" {
		qtyStr := r.FormValue("qty")
		qty, err := strconv.Atoi(qtyStr)
		if qty > 999 {
			qty = 999 // N-16: bounded cart arithmetic
		}
		if err != nil || qty <= 0 {
			delete(cart, productID)
		} else if item, ok := cart[productID]; ok {
			item.Qty = int64(qty)
			cart[productID] = item
		}
	}
	if err := SaveCart(ctx, a.deps.RDB, uid, cart); err != nil {
		log.Printf("server: save cart failed: %v", err)
	}
	http.Redirect(w, r, "/cart", http.StatusSeeOther)
}

// checkoutGroups assembles per-vendor groups: items, totals, active shipping
// options and shop identity. EVERY checkout render must use it. The failure
// path previously left VendorGroups nil, so a CAPTCHA mistake removed all
// shipping radios and the buyer could not re-submit.
func (a *App) checkoutGroups(ctx context.Context, pool *pgxpool.Pool, cart Cart) ([]CheckoutVendorGroup, int64) {
	var total int64
	groupsMap := map[string]*CheckoutVendorGroup{}
	for _, item := range cart {
		line := item.PriceUSDCents * int64(item.Qty)
		total += line
		g, exists := groupsMap[item.VendorID]
		if !exists {
			g = &CheckoutVendorGroup{VendorID: item.VendorID}
			groupsMap[item.VendorID] = g
		}
		g.Items = append(g.Items, item)
		g.ItemsTotal += line
	}
	groups := make([]CheckoutVendorGroup, 0, len(groupsMap))
	for _, g := range groupsMap {
		if vuid, ok := parseUUID(g.VendorID); ok {
			if opts, err := ShippingListActiveByVendor(ctx, pool, vuid); err == nil {
				for _, o := range opts {
					g.Options = append(g.Options, CheckoutShippingOption{
						IDStr: uuidString(o.ID), Title: o.Title, Eta: o.Eta, PriceUSDCents: o.PriceUSDCents,
					})
				}
			}
		}
		groups = append(groups, *g)
	}
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		for i := range groups {
			if vuid, ok := parseUUID(groups[i].VendorID); ok {
				groups[i].ShopName, groups[i].ShopHandle = vendorShopInfo(ctx, pool, vuid)
			}
		}
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].VendorID < groups[j].VendorID })
	return groups, total
}

func (a *App) handleCheckoutGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	cart, err := GetCart(ctx, a.deps.RDB, uid)
	if err != nil {
		log.Printf("server: get cart failed: %v", err)
		writeGenericError(w)
		return
	}
	if len(cart) == 0 {
		http.Redirect(w, r, "/cart", http.StatusSeeOther)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	groups, total := a.checkoutGroups(ctx, pool, cart)

	data := CheckoutData{AuthData: a.baseData(r), Cart: cart, TotalSat: total, VendorGroups: groups}
	if data.Captcha = a.newChallenge(w, r, "checkout"); data.Captcha == nil {
		return
	}
	a.renderCheckout(w, "checkout", http.StatusOK, data)
}

type stockLine struct {
	pid pgtype.UUID
	qty int64
}

// rollbackCheckout restores every already-decremented stock line BEFORE deleting the
// checkout's orders; without the compensation, rolled-back checkouts permanently lost stock.
func rollbackCheckout(ctx context.Context, pool *pgxpool.Pool, ref pgtype.UUID, dec []stockLine) {
	for _, d := range dec {
		if _, err := pool.Exec(ctx, `UPDATE products SET stock = stock + $1 WHERE id=$2`, d.qty, d.pid); err != nil {
			log.Printf("server: rollback stock restore failed: %v", sanitizedErr(err))
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM orders WHERE checkout_ref=$1`, ref); err != nil {
		log.Printf("server: checkout rollback failed: %v", err)
	}
}

func (a *App) handleCheckoutSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	data := CheckoutData{AuthData: a.baseData(r)}
	var liveCart Cart

	fail := func(msg string) {
		data.Error = msg
		cart := liveCart
		if cart == nil {
			cart, _ = GetCart(ctx, a.deps.RDB, uid)
		}
		data.Cart = cart
		if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
			groups, total := a.checkoutGroups(ctx, pool, cart)
			data.VendorGroups, data.TotalSat = groups, total
		}
		if data.Captcha = a.newChallenge(w, r, "checkout"); data.Captcha == nil {
			return
		}
		a.renderCheckout(w, "checkout", http.StatusUnprocessableEntity, data)
	}

	if honeypotTriggered(r) || !a.requireFriction(w, r, "checkout") {
		fail("Human verification failed, please try again.")
		return
	}
	cart, err := GetCart(ctx, a.deps.RDB, uid)
	if err != nil || len(cart) == 0 {
		http.Redirect(w, r, "/cart", http.StatusSeeOther)
		return
	}
	delivery := strings.TrimSpace(r.FormValue("delivery_instructions"))
	if delivery == "" {
		fail("Please provide a delivery address / instructions.")
		return
	}
	if len(delivery) > 2000 {
		fail("Delivery instructions are too long (max 2000 characters).")
		return
	}
	refundAddr := strings.TrimSpace(r.FormValue("refund_address"))
	if len(refundAddr) < 10 {
		fail("Please provide a refund XMR address (used if the order is refunded).")
		return
	}
	if vok, vnet, verr := CheckXMRAddress(ctx, refundAddr); verr != nil {
		fail("could not verify that refund address right now; please try again")
		return
	} else if !vok {
		fail("that does not look like a valid Monero refund address")
		return
	} else if want, nerr := DaemonNettype(ctx); nerr == nil && want != "" && vnet != "" && vnet != want {
		fail("that refund address is on " + vnet + "; this market runs on " + want)
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		fail("Internal server error: database pool unavailable.")
		return
	}
	customerUUID, ok := parseUUID(uid)
	if !ok {
		fail("Invalid user session.")
		return
	}

	liveCart = cart
	// Re-validate authoritative price/stock/status from DB (cart may be stale).
	for pid, item := range cart {
		puid, ok := parseUUID(pid)
		if !ok {
			delete(cart, pid)
			continue
		}
		var price, stock int64
		var status string
		var vid pgtype.UUID
		if err := pool.QueryRow(ctx, `SELECT p.price_usd_cents, p.stock, p.status, p.vendor_id FROM products p JOIN vendors v ON v.id=p.vendor_id WHERE p.id=$1 AND v.approved`, puid).Scan(&price, &stock, &status, &vid); err != nil || status != "active" {
			fail("An item in your cart is no longer available. Please refresh your cart.")
			return
		}
		if item.Qty > stock {
			fail("Insufficient stock for " + item.Title + ". Please reduce quantity.")
			return
		}
		item.PriceUSDCents = price
		item.VendorID = uuidString(vid)
		cart[pid] = item
	}
	// Validate one shipping selection per vendor that offers options.
	vendorSet := map[string]bool{}
	for _, item := range cart {
		vendorSet[item.VendorID] = true
	}
	selected := map[string]ShippingChoice{}
	for vid := range vendorSet {
		vuid, ok := parseUUID(vid)
		if !ok {
			continue
		}
		opts, err := ShippingListActiveByVendor(ctx, pool, vuid)
		if err != nil {
			fail("Failed to load shipping options.")
			return
		}
		if len(opts) == 0 {
			fail("A vendor in your cart no longer has active shipping options. Please remove their items.")
			return
		}
		selStr := strings.TrimSpace(r.FormValue("shipping_" + vid))
		if selStr == "" {
			fail("Please choose a shipping method for every vendor.")
			return
		}
		selID, ok := parseUUID(selStr)
		if !ok {
			fail("Invalid shipping selection.")
			return
		}
		found := false
		for _, o := range opts {
			if uuidString(o.ID) == uuidString(selID) {
				selected[vid] = ShippingChoice{OptionID: o.ID, Cents: o.PriceUSDCents}
				found = true
			}
		}
		if !found {
			fail("Invalid shipping selection.")
			return
		}
	}

	// F-10: in production the settlement rate MUST come from the live oracle.
	// A nil oracle previously fell through to a built-in static default that
	// prices invoices at a hardcoded $150/XMR — fail closed instead.
	if os.Getenv("APP_ENV") == "production" && ratesOracle == nil {
		log.Printf("ALERT server: checkout refused, exchange-rate oracle not wired in production")
		fail("Checkout is temporarily unavailable: rate service not ready.")
		return
	}

	// Fail closed on price: never create an invoice from a guessed rate.
	if os.Getenv("APP_ENV") == "production" && ratesOracle != nil {
		if ready, why := ratesOracle.SettlementReady(); !ready {
			log.Printf("server: checkout refused, settlement rate not trustworthy")
			fail("Checkout is temporarily unavailable: " + why)
			return
		}
	}
	// F-06: read the commission BEFORE any order rows exist so a settings-read
	// failure cannot leave committed orders without locked terms. Missing row
	// defaults to 0; a genuine error refuses checkout outright.
	var bps int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT value FROM site_settings WHERE key='platform_fee_bps'),'0')::bigint`).Scan(&bps); err != nil {
		log.Printf("ALERT checkout: platform_fee_bps read failed: %v", sanitizedErr(err))
		fail("service unavailable, please try again")
		return
	}
	checkoutRef, orderIDs, err := SplitCartIntoVendorOrders(ctx, pool, customerUUID, cart)
	if err != nil {
		log.Printf("server: order splitting failed: %v", sanitizedErr(err))
		fail("Failed to create orders. Please try again.")
		return
	}
	var decremented []stockLine
	// Oversell guard: atomic stock decrement (exactly once per line item),
	// roll back the whole checkout if any line is short. Previously this loop
	// was duplicated verbatim, which decremented every product's stock twice
	// per successful order — permanent inventory loss and phantom overselling.
	for _, oid := range orderIDs {
		irows, qerr := pool.Query(ctx, `SELECT product_id, qty FROM order_items WHERE order_id=$1`, oid)
		if qerr != nil {
			// F-05: fail closed. Skipping the decrement on a query error would
			// leave an order with no stock reservation — oversell. Roll back what
			// we already decremented and refuse the checkout.
			log.Printf("ALERT checkout: order_items query failed for order %s: %v", uuidString(oid), sanitizedErr(qerr))
			rollbackCheckout(ctx, pool, checkoutRef, decremented)
			fail("service unavailable, please try again")
			return
		}
		type line struct {
			pid pgtype.UUID
			qty int64
		}
		var lines []line
		for irows.Next() {
			var l line
			if irows.Scan(&l.pid, &l.qty) == nil {
				lines = append(lines, l)
			}
		}
		irows.Close()
		for _, l := range lines {
			tag, uerr := pool.Exec(ctx, `UPDATE products SET stock = stock - $1 WHERE id=$2 AND stock >= $1`, l.qty, l.pid)
			if uerr == nil && tag.RowsAffected() == 1 {
				decremented = append(decremented, stockLine{l.pid, l.qty})
			}
			if uerr != nil || tag.RowsAffected() == 0 {
				rollbackCheckout(ctx, pool, checkoutRef, decremented)
				fail("An item in your cart went out of stock. Please refresh your cart.")
				return
			}
		}
	}

	oracle := ratesOracle
	if oracle == nil {
		oracle = NewExchangeRates()
	}
	provider := NewMoneroProvider()

	for _, orderID := range orderIDs {
		var vendorUUID pgtype.UUID
		var orderItemsTotal int64
		if err := pool.QueryRow(ctx, `SELECT vendor_id, total_usd_cents FROM orders WHERE id=$1`, orderID).
			Scan(&vendorUUID, &orderItemsTotal); err != nil {
			log.Printf("server: order total lookup failed: %v", sanitizedErr(err))
			rollbackCheckout(ctx, pool, checkoutRef, decremented)
			fail("Failed to finalize order totals.")
			return
		}
		choice := selected[uuidString(vendorUUID)]
		newTotal := orderItemsTotal + choice.Cents
		var vendorUser pgtype.UUID
		_ = pool.QueryRow(ctx, `SELECT user_id FROM vendors WHERE id=$1`, vendorUUID).Scan(&vendorUser)
		cipher, cerr := encryptToVendor(ctx, pool, vendorUser, delivery)
		if cerr != nil {
			rollbackCheckout(ctx, pool, checkoutRef, decremented)
			fail("A vendor in your cart must publish a PGP key before accepting orders (your address is encrypted to them).")
			return
		}
		xmrAmount, fxErr := oracle.USDCentsToPiconero(newTotal)
		if fxErr != nil || xmrAmount <= 0 {
			rollbackCheckout(ctx, pool, checkoutRef, decremented)
			fail("Checkout is temporarily unavailable: no trustworthy exchange rate.")
			return
		}
		xmrAmount = ((xmrAmount + 500000) / 1000000) * 1000000

		addr, pid, err := provider.CreatePaymentAddress(ctx, orderID)
		if err != nil {
			log.Printf("server: failed to create XMR address for order %s: %v", uuidString(orderID), err)
			rollbackCheckout(ctx, pool, checkoutRef, decremented)
			fail("Failed to generate payment address.")
			return
		}
		if _, err := pool.Exec(ctx, `
			UPDATE orders
			SET total_usd_cents=$1, shipping_option_id=$2, shipping_usd_cents=$3,
			    xmr_address=$4, xmr_payment_id=$5, xmr_amount_piconero=$6, refund_address=$8, shipping_ciphertext=$9, status='awaiting_payment'
			WHERE id=$7
		`, newTotal, choice.OptionID, choice.Cents, addr, pid, xmrAmount, orderID, refundAddr, cipher); err != nil {
			log.Printf("server: failed to update order %s: %v", uuidString(orderID), err)
			rollbackCheckout(ctx, pool, checkoutRef, decremented)
			fail("Failed to save payment details.")
			return
		}
		if err := notifyOrder(ctx, pool, orderID, "created"); err != nil {
			log.Printf("server: order notify(created) failed: %v", sanitizedErr(err))
		}
	}

	emptyCart := make(Cart)
	if err := SaveCart(ctx, a.deps.RDB, uid, emptyCart); err != nil {
		log.Printf("server: clear cart after checkout failed: %v", sanitizedErr(err))
	}
	// Lock the commission on these orders NOW: the admin may change the rate
	// later, and an in-flight order must keep the terms the vendor agreed to.
	// F-06: bps was read BEFORE SplitCartIntoVendorOrders (fail closed there),
	// so no order can exist without locked terms; lock unconditionally, even
	// when 0, so a mid-flight default-rate change cannot leak into these rows.
	for _, oid := range orderIDs {
		if _, err := pool.Exec(ctx, `UPDATE orders SET platform_fee_bps=$1 WHERE id=$2 AND status='awaiting_payment'`, bps, oid); err != nil {
			log.Printf("server: lock commission failed: %v", sanitizedErr(err))
		}
	}
	http.Redirect(w, r, checkoutLandingPath(orderIDs, checkoutRef), http.StatusSeeOther)
}

// vendorShopInfo resolves a vendor's display name and shop handle for UI.
// Degrades gracefully: join fails -> shop_name only; that fails -> empty and
// the template falls back to the raw vendor id.
func vendorShopInfo(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) (string, string) {
	var name, handle string
	err := pool.QueryRow(ctx, `
		SELECT v.shop_name, COALESCE(u.username, '')
		FROM vendors v LEFT JOIN users u ON u.id = v.user_id
		WHERE v.id = $1`, vendorID).Scan(&name, &handle)
	if err == nil {
		return name, handle
	}
	if err2 := pool.QueryRow(ctx, `SELECT shop_name FROM vendors WHERE id=$1`, vendorID).Scan(&name); err2 == nil {
		return name, ""
	}
	return "", ""
}

// checkoutLandingPath drops the buyer straight onto the invoice when there is
// exactly one, instead of making them hunt the orders list while the 12-hour
// payment window burns. Multi-vendor carts produce several invoices, so those
// still land on the reference list — sending them to one pay page would hide
// the others and strand unpaid orders.
func checkoutLandingPath(orderIDs []pgtype.UUID, checkoutRef pgtype.UUID) string {
	if len(orderIDs) == 1 && orderIDs[0].Valid {
		return "/orders/" + uuidString(orderIDs[0]) + "/pay"
	}
	return "/orders?ref=" + uuidString(checkoutRef)
}
