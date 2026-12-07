#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# 1. Delete the conflicting file I accidentally created
if os.path.exists("internal/server/admin_withdrawal_handlers.go"):
    os.remove("internal/server/admin_withdrawal_handlers.go")
    plog("  ✅ Removed duplicate admin_withdrawal_handlers.go")

# 2. Patch the existing withdrawal_handlers.go to actually fetch data
plog("\n=== Patching existing withdrawal_handlers.go ===")
path = "internal/server/withdrawal_handlers.go"
with open(path) as f:
    code = f.read()

# Add time and pgxpool imports if missing
if '"time"' not in code:
    code = code.replace('import (', 'import (\n\t"time"')
if '"github.com/jackc/pgx/v5/pgxpool"' not in code:
    code = code.replace('import (', 'import (\n\t"github.com/jackc/pgx/v5/pgxpool"')

# Replace the empty handleAdminWithdrawals with a real implementation
old_handler = '''func (a *App) handleAdminWithdrawals(w http.ResponseWriter, r *http.Request) {
	// Admin view for pending withdrawals
	data := a.baseData(r)
	a.render(w, "admin_withdrawals", http.StatusOK, data)
}'''

new_handler = '''type AdminWithdrawalView struct {
	IDStr      string
	VendorName string
	AmountPico int64
	XmrAddress string
	Status     string
	CreatedAt  string
}

type AdminWithdrawalsData struct {
	AuthData
	Withdrawals []AdminWithdrawalView
	Error       string
}

func (a *App) handleAdminWithdrawals(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		writeGenericError(w)
		return
	}
	data := AdminWithdrawalsData{AuthData: a.baseData(r)}
	
	rows, err := pool.Query(r.Context(), `
		SELECT w.id, u.username, w.amount_piconero, w.xmr_address, w.status, w.created_at
		FROM withdrawals w 
		JOIN vendors v ON v.id = w.vendor_id 
		JOIN users u ON u.id = v.user_id
		ORDER BY w.created_at DESC`)
	if err != nil {
		data.Error = "Could not load withdrawals"
	} else {
		defer rows.Close()
		for rows.Next() {
			var wd AdminWithdrawalView
			var id pgtype.UUID
			var created time.Time
			if err := rows.Scan(&id, &wd.VendorName, &wd.AmountPico, &wd.XmrAddress, &wd.Status, &created); err == nil {
				wd.IDStr = uuidString(id)
				wd.CreatedAt = created.Format("2006-01-02 15:04")
				data.Withdrawals = append(data.Withdrawals, wd)
			}
		}
	}
	a.renderAs(w, "admin_withdrawals", http.StatusOK, data)
}'''

if old_handler in code:
    code = code.replace(old_handler, new_handler, 1)
    with open(path, "w") as f:
        f.write(code)
    plog("  ✅ Updated handleAdminWithdrawals to fetch real data")
else:
    plog("  ⚠️  Could not find exact handler to patch. Manual check needed.")

# 3. Update the template to use the real data structure
plog("\n=== Updating page_admin_withdrawals.html ===")
tpl_path = "web/templates/page_admin_withdrawals.html"
with open(tpl_path, "w") as f:
    f.write('''{{template "layout" .}}
{{define "title"}}Withdrawal Queue · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header">
    <h1>Withdrawal Requests</h1>
    <a href="/admin" class="btn-secondary">← Back to Dashboard</a>
  </div>

  {{if .Error}}
  <div class="flash" role="alert" style="border-color:var(--danger,#f87171); color:#fca5a5; margin-bottom:1rem;">{{.Error}}</div>
  {{end}}

  <div class="table-container" style="margin-top: 1.5rem;">
    <table class="data-table">
      <thead>
        <tr>
          <th>Vendor</th>
          <th>Amount (XMR)</th>
          <th>Destination Address</th>
          <th>Requested</th>
          <th>Status</th>
          <th>Actions</th>
        </tr>
      </thead>
      <tbody>
      {{if .Withdrawals}}
        {{range .Withdrawals}}
        <tr>
          <td><strong>{{.VendorName}}</strong></td>
          <td>{{fmtXMR .AmountPico}} XMR</td>
          <td><code style="word-break:break-all;">{{.XmrAddress}}</code></td>
          <td>{{.CreatedAt}}</td>
          <td><span class="badge {{if eq .Status "pending"}}badge-muted{{else if eq .Status "approved"}}badge-success{{else}}badge-danger{{end}}">{{.Status}}</span></td>
          <td>
            {{if eq .Status "pending"}}
            <form method="post" action="/admin/withdrawals/{{.IDStr}}/review" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <input type="hidden" name="status" value="approved">
              <button type="submit" class="button btn-sm">Approve</button>
            </form>
            <form method="post" action="/admin/withdrawals/{{.IDStr}}/review" style="display:inline;">
              <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
              <input type="hidden" name="status" value="rejected">
              <button type="submit" class="btn-danger btn-sm">Reject</button>
            </form>
            {{else}}
            <span class="muted">Processed</span>
            {{end}}
          </td>
        </tr>
        {{end}}
      {{else}}
        <tr><td colspan="6" class="text-muted" style="text-align: center; padding: 2rem;">No withdrawal requests at this time.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
</section>
{{end}}
''')
plog("  ✅ page_admin_withdrawals.html updated")

# 4. Gates
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass")

# 5. Commit
plog("\n📦 Commit + push...")
subprocess.run(["git","add", path, tpl_path], check=True)
# Also remove the deleted file from git if it was tracked
run(["git","rm","--cached","internal/server/admin_withdrawal_handlers.go"])
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(withdrawals): remove duplicate handler, patch existing to fetch real data"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Duplicate declaration fixed. Withdrawal queue now shows real data.")
