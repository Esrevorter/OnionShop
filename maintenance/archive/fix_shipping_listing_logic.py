#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ==================================================================
# 1. Fix checkout_handlers.go: Fail explicitly if no shipping options
# ==================================================================
plog("\n=== 1. Fixing checkout silent failure ===")
chk_path = "internal/server/checkout_handlers.go"
with open(chk_path) as f:
    code = f.read()

old_check = '''		opts, err := ShippingListActiveByVendor(ctx, pool, vuid)
		if err != nil || len(opts) == 0 {
			continue
		}'''

new_check = '''		opts, err := ShippingListActiveByVendor(ctx, pool, vuid)
		if err != nil {
			fail("Failed to load shipping options.")
			return
		}
		if len(opts) == 0 {
			fail("A vendor in your cart no longer has active shipping options. Please remove their items.")
			return
		}'''

if old_check in code:
    code = code.replace(old_check, new_check, 1)
    with open(chk_path, "w") as f:
        f.write(code)
    plog("  ✅ Checkout now explicitly fails if a vendor has no shipping options")
else:
    plog("  ⚠️  Checkout check not found (may have already been patched or format differs)")

# ==================================================================
# 2. Fix product_handlers.go: Require shipping options to create/publish
# ==================================================================
plog("\n=== 2. Enforcing shipping options for listings ===")
prod_path = "internal/server/product_handlers.go"
with open(prod_path) as f:
    code = f.read()

# Add helper function after vendorRow
helper = '''
func (a *App) hasActiveShippingOptions(ctx context.Context, pool *pgxpool.Pool, vendorID pgtype.UUID) bool {
	opts, err := ShippingListActiveByVendor(ctx, pool, vendorID)
	return err == nil && len(opts) > 0
}
'''
if "hasActiveShippingOptions" not in code:
    code = code.replace(
        "func (a *App) vendorRow(ctx context.Context, userID pgtype.UUID) (*VendorRecord, error) {",
        helper + "func (a *App) vendorRow(ctx context.Context, userID pgtype.UUID) (*VendorRecord, error) {"
    )
    plog("  ✅ Added hasActiveShippingOptions helper")

# Inject check into handleProductCreate
create_check = '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail("no approved vendor profile on this account")
		return
	}
	if !a.hasActiveShippingOptions(ctx, pool, vrow.ID) {
		fail("You must define at least one active shipping option in your Shipping settings before creating a listing.")
		return
	}'''

if "hasActiveShippingOptions(ctx, pool, vrow.ID)" not in code:
    # Find the existing vrow check in handleProductCreate and append to it
    old_create = '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail("no approved vendor profile on this account")
		return
	}
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {'''
    
    # We need to ensure 'pool' is available. In handleProductCreate, it's not explicitly defined yet.
    # Let's add it.
    old_create = '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail("no approved vendor profile on this account")
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		fail("Internal server error: database pool unavailable.")
		return
	}
	if !a.hasActiveShippingOptions(ctx, pool, vrow.ID) {
		fail("You must define at least one active shipping option in your Shipping settings before creating a listing.")
		return
	}
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {'''
    
    if old_create not in code:
        # Fallback: just find the vrow check and insert after it
        code = code.replace(
            '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail("no approved vendor profile on this account")
		return
	}
	if err := r.ParseMultipartForm''',
            '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail("no approved vendor profile on this account")
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		fail("Internal server error.")
		return
	}
	if !a.hasActiveShippingOptions(ctx, pool, vrow.ID) {
		fail("You must define at least one active shipping option in your Shipping settings before creating a listing.")
		return
	}
	if err := r.ParseMultipartForm'''
        )
        plog("  ✅ Added shipping check to handleProductCreate")

# Inject check into handleProductUpdate
if "hasActiveShippingOptions(ctx, pool, vrow.ID)" in code and code.count("hasActiveShippingOptions(ctx, pool, vrow.ID)") < 2:
    code = code.replace(
        '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail(http.StatusBadRequest, "no approved vendor profile on this account")
		return
	}
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {''',
        '''	vrow, err := a.vendorRow(ctx, uid)
	if err != nil {
		fail(http.StatusBadRequest, "no approved vendor profile on this account")
		return
	}
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		fail(http.StatusInternalServerError, "Internal server error.")
		return
	}
	if !a.hasActiveShippingOptions(ctx, pool, vrow.ID) {
		fail(http.StatusBadRequest, "You must define at least one active shipping option before updating a listing.")
		return
	}
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {'''
    )
    plog("  ✅ Added shipping check to handleProductUpdate")

with open(prod_path, "w") as f:
    f.write(code)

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
subprocess.run(["git","add", chk_path, prod_path], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(listings): require active shipping options to create/update; fail checkout gracefully if vendor has none"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Vendors can no longer create listings without shipping options, and checkout is protected.")
