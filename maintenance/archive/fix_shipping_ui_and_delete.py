#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# 1. Clean up the template: Remove Description field, add Error display
plog = lambda m: print(m, flush=True)
plog("\n=== 1. Cleaning up Vendor Shipping UI ===")
tpl_path = "web/templates/page_vendor_shipping.html"
with open(tpl_path) as f:
    tpl = f.read()

# Remove the Description label and input
tpl = tpl.replace('''      <label for="description">Description (max 500)</label>
      <input id="description" name="description" maxlength="500" placeholder="7-14 days, tracked">''', '')

# Remove the Description from the table row (the <br><span...> part)
tpl = tpl.replace('<br><span class="muted">{{.Description}}</span>', '')

# Add an error display block at the top of the section
error_block = '''  {{if .Error}}
  <div class="flash" role="alert" style="border-color:var(--danger,#f87171); color:#fca5a5; margin-bottom:1rem;">{{.Error}}</div>
  {{end}}
'''
# Insert after the <section class="admin-layout"> line
tpl = tpl.replace('<section class="admin-layout">', '<section class="admin-layout">\n' + error_block, 1)

with open(tpl_path, "w") as f:
    f.write(tpl)
plog("  ✅ Removed Description field and added Error display")

# 2. Fix the Delete logic and remove Description parsing from Handler
plog("\n=== 2. Fixing Delete Logic ===")
handler_path = "internal/server/shipping_handlers.go"
with open(handler_path) as f:
    code = f.read()

# Remove description parsing
code = code.replace('\tdesc := strings.TrimSpace(r.FormValue("description"))\n', '')
code = code.replace('\tif len(desc) > 500 {\n\t\tdesc = desc[:500]\n\t}\n', '')
# Update the ShippingCreate call to pass empty string for description
code = code.replace('Description: desc,', 'Description: "",')

# Fix the Delete handler to check for usage
old_delete = '''func (a *App) handleShippingDelete(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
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
		writeGenericError(w)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = ShippingDelete(r.Context(), pool, id, vrow.ID)
	http.Redirect(w, r, "/vendor/shipping", http.StatusSeeOther)
}'''

new_delete = '''func (a *App) handleShippingDelete(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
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
		writeGenericError(w)
		return
	}
	id, err := parseUUIDParam(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	
	// Check if this option is used in any orders
	var usageCount int
	_ = pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM orders WHERE shipping_option_id=$1`, id).Scan(&usageCount)
	if usageCount > 0 {
		// Cannot delete, redirect with error
		http.Redirect(w, r, "/vendor/shipping?error=cannot_delete_in_use", http.StatusSeeOther)
		return
	}

	if err := ShippingDelete(r.Context(), pool, id, vrow.ID); err != nil {
		writeGenericError(w)
		return
	}
	http.Redirect(w, r, "/vendor/shipping", http.StatusSeeOther)
}'''

if old_delete in code:
    code = code.replace(old_delete, new_delete)
    with open(handler_path, "w") as f:
        f.write(code)
    plog("  ✅ Delete logic fixed (checks for usage)")
else:
    plog("  ⚠️ Could not find exact delete function to patch. Manual check needed.")

# 3. Handle the error query param in the List handler
plog("\n=== 3. Wiring Error Message ===")
list_handler = '''func (a *App) handleShippingList(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.shippingPool()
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
		writeGenericError(w)
		return
	}
	opts, err := ShippingListByVendor(r.Context(), pool, vrow.ID)
	if err != nil {
		writeGenericError(w)
		return
	}
	data := ShippingData{AuthData: a.baseData(r), ShippingOptions: opts}
	if r.URL.Query().Get("error") == "cannot_delete_in_use" {
		data.Error = "Cannot delete: this shipping option is attached to existing orders. Please Disable it instead."
	}
	a.renderAs(w, "vendor_shipping", http.StatusOK, data)
}'''

# Replace the existing handleShippingList
import re
code = re.sub(r'func \(a \*App\) handleShippingList\(w http\.ResponseWriter, r \*http\.Request\) \{.*?a\.renderAs\(w, "vendor_shipping", http\.StatusOK, ShippingData\{AuthData: a\.baseData\(r\), ShippingOptions: opts\}\)\n\}', list_handler, code, flags=re.DOTALL)

with open(handler_path, "w") as f:
    f.write(code)
plog("  ✅ Error message wired to UI")

# Gates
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
subprocess.run(["git","add", tpl_path, handler_path], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(shipping): remove description field, fix delete logic for used options"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Refresh the page.")
