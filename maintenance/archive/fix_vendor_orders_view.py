#!/usr/bin/env python3
import subprocess, sys, os, base64, re

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

plog = lambda m: print(m, flush=True)

# ==================================================================
# 1. Update orders_page.go to support both Customer and Vendor views
# ==================================================================
plog("\n=== 1. Updating orders_page.go ===")
path = "internal/server/orders_page.go"
with open(path) as f:
    code = f.read()

# 1a. Add CustomerName to OrderView and IsVendorView to OrdersData
code = code.replace(
    "type OrderView struct {\n\tIDStr            string\n\tStatus           string\n\tShopName         string",
    "type OrderView struct {\n\tIDStr            string\n\tStatus           string\n\tCustomerName     string // Populated for vendor view\n\tShopName         string // Populated for customer view"
)
code = code.replace(
    "type OrdersData struct {\n\tAuthData\n\tOrders []OrderView\n}",
    "type OrdersData struct {\n\tAuthData\n\tOrders       []OrderView\n\tIsVendorView bool\n}"
)

# 1b. Replace the entire file content with the corrected version
new_code = '''package server

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type OrderItemView struct {
	Title         string
	Qty           int64
	PriceUSDCents int64
}

type OrderView struct {
	IDStr            string
	Status           string
	CustomerName     string // Populated for vendor view
	ShopName         string // Populated for customer view
	ShippingTitle    string
	XmrAddress       string
	XmrPaymentID     string
	CreatedAt        string
	TotalUSDCents    int64
	ShippingUSDCents int64
	XmrPiconero      int64
	Items            []OrderItemView
}

type OrdersData struct {
	AuthData
	Orders       []OrderView
	IsVendorView bool
}

func scanOrders(rows pgx.Rows, isVendor bool, pool *pgxpool.Pool, ctx context.Context) ([]OrderView, error) {
	defer rows.Close()
	var out []OrderView
	for rows.Next() {
		var o OrderView
		var id pgtype.UUID
		var created interface{}
		var nameOrShop string
		
		if err := rows.Scan(&id, &o.Status, &o.TotalUSDCents, &o.ShippingUSDCents, &o.XmrPiconero,
			&o.XmrAddress, &o.XmrPaymentID, &nameOrShop, &o.ShippingTitle, &created); err != nil {
			return nil, fmt.Errorf("server: scan order: %w", err)
		}
		
		if isVendor {
			o.CustomerName = nameOrShop
		} else {
			o.ShopName = nameOrShop
		}
		
		o.IDStr = uuidString(id)
		cs := fmt.Sprintf("%v", created)
		if len(cs) > 16 {
			cs = cs[:16]
		}
		o.CreatedAt = cs
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	
	for i := range out {
		oid, ok := parseUUID(out[i].IDStr)
		if !ok {
			continue
		}
		irows, err := pool.Query(ctx, `SELECT product_title, qty, unit_price_usd_cents FROM order_items WHERE order_id=$1 ORDER BY id`, oid)
		if err != nil {
			continue
		}
		for irows.Next() {
			var it OrderItemView
			if err := irows.Scan(&it.Title, &it.Qty, &it.PriceUSDCents); err == nil {
				out[i].Items = append(out[i].Items, it)
			}
		}
		irows.Close()
	}
	return out, nil
}

func ListCustomerOrders(ctx context.Context, pool *pgxpool.Pool, customerID pgtype.UUID) ([]OrderView, error) {
	rows, err := pool.Query(ctx, `
		SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(v.shop_name,''), COALESCE(s.title,''), o.created_at
		FROM orders o
		LEFT JOIN vendors v ON v.id = o.vendor_id
		LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		WHERE o.customer_id = $1
		ORDER BY o.created_at DESC`, customerID)
	if err != nil {
		return nil, fmt.Errorf("server: list customer orders: %w", err)
	}
	return scanOrders(rows, false, pool, ctx)
}

func ListVendorOrders(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) ([]OrderView, error) {
	rows, err := pool.Query(ctx, `
		SELECT o.id, o.status, o.total_usd_cents, o.shipping_usd_cents, o.xmr_amount_piconero,
		       COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),
		       COALESCE(u.username,''), COALESCE(s.title,''), o.created_at
		FROM orders o
		LEFT JOIN users u ON u.id = o.customer_id
		LEFT JOIN shipping_options s ON s.id = o.shipping_option_id
		WHERE o.vendor_id = $1
		ORDER BY o.created_at DESC`, vendorID)
	if err != nil {
		return nil, fmt.Errorf("server: list vendor orders: %w", err)
	}
	return scanOrders(rows, true, pool, ctx)
}

func (a *App) renderOrdersPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := CurrentUserID(ctx, a.sm)
	role := CurrentRole(ctx, a.sm)
	data := OrdersData{AuthData: a.baseData(r)}
	
	if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
		if cuid, ok := parseUUID(uid); ok {
			var orders []OrderView
			var err error
			
			if role == "vendor" || role == "admin" {
				data.IsVendorView = true
				orders, err = ListVendorOrders(ctx, pool, cuid)
			} else {
				data.IsVendorView = false
				orders, err = ListCustomerOrders(ctx, pool, cuid)
			}
			
			if err != nil {
				log.Printf("server: list orders failed: %v", sanitizedErr(err))
			} else {
				data.Orders = orders
			}
		}
	}
	a.renderAs(w, "orders", http.StatusOK, data)
}
'''
with open(path, "w") as f:
    f.write(new_code)
plog("  ✅ orders_page.go updated with role-aware queries")

# ==================================================================
# 2. Update page_orders.html to show Customer Name for vendors
# ==================================================================
plog("\n=== 2. Updating page_orders.html ===")
tpl_path = "web/templates/page_orders.html"
with open(tpl_path) as f:
    tpl = f.read()

# Update empty state to be role-aware
tpl = tpl.replace(
    '<p>You have no orders yet. <a href="/">Browse the marketplace</a> to get started.</p>',
    '{{if .IsVendorView}}<p>You have no incoming orders yet.</p>{{else}}<p>You have no orders yet. <a href="/">Browse the marketplace</a> to get started.</p>{{end}}'
)

# Update the Vendor/Customer line to be role-aware
tpl = tpl.replace(
    '<p class="muted">Vendor: {{.ShopName}}{{if .ShippingTitle}} · Shipping: {{.ShippingTitle}}{{end}}</p>',
    '<p class="muted">{{if .IsVendorView}}Customer: {{.CustomerName}}{{else}}Vendor: {{.ShopName}}{{end}}{{if .ShippingTitle}} · Shipping: {{.ShippingTitle}}{{end}}</p>'
)

with open(tpl_path, "w") as f:
    f.write(tpl)
plog("  ✅ page_orders.html updated to show Customer name for vendors")

# ==================================================================
# 3. Gates and Commit
# ==================================================================
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass")

plog("\n📦 Commit + push...")
subprocess.run(["git","add", path, tpl_path], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(orders): role-aware order listing (vendors see incoming orders with customer name)"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Log in as vendor and check /orders.")
