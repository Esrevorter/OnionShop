#!/usr/bin/env python3
import subprocess, sys, re, glob

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

print("🔄 Syncing from GitHub...")
p = run(["git","pull","--ff-only"])
print("  " + (p.stdout or p.stderr).strip().split("\n")[-1])

# ---- 1) hide the leftover question text for vendors
for path in glob.glob("web/templates/*.html"):
    src = open(path).read()
    m = re.search(r'[ \t]*<p[^>]*>Have something to offer\?</p>', src)
    if m and '{{if not .IsVendor}}' not in src[max(0,m.start()-40):m.start()]:
        src = src[:m.start()] + '{{if not .IsVendor}}\n' + m.group(0) + '\n{{end}}' + src[m.end():]
        open(path, "w").write(src)
        print("  ✅ wrapped leftover CTA text in " + path)

# ---- 2) AuthData.VendorApplicationPending + baseData population
ahp = "internal/server/auth_handlers.go"
ah = open(ahp).read()
if "VendorApplicationPending" not in ah:
    ms = re.search(r'(type AuthData struct \{)', ah)
    ah = ah[:ms.end()] + '\n\tVendorApplicationPending bool' + ah[ms.end():]
    mb = re.search(r'func \(a \*App\) baseData\(r \*http\.Request\) .*?\n\}', ah, re.S)
    block = mb.group(0)
    idx = block.rfind("\n\treturn d")
    add = (
        "\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n"
        "\t\tif uid := CurrentUserID(r.Context(), a.sm); uid != \"\" {\n"
        "\t\t\tif u, ok := parseUUID(uid); ok {\n"
        "\t\t\t\tvar approved bool\n"
        "\t\t\t\tif err := pool.QueryRow(r.Context(), `SELECT approved FROM vendors WHERE user_id=$1`, u).Scan(&approved); err == nil {\n"
        "\t\t\t\t\td.VendorApplicationPending = !approved\n"
        "\t\t\t\t}\n"
        "\t\t\t}\n"
        "\t\t}\n"
        "\t}\n")
    ah = ah.replace(block, block[:idx] + "\n" + add + block[idx:], 1)
    open(ahp, "w").write(ah)
    print("  ✅ VendorApplicationPending added + populated in baseData")
else:
    print("  ℹ️  field already present")

# ---- 3) apply template: three states (vendor / pending / form)
target = None
for path in glob.glob("web/templates/*.html"):
    s = open(path).read()
    if 'action="/vendor/apply"' in s and "<form" in s:
        target = path
        break
if not target:
    print("  ❌ apply template not found"); sys.exit(1)
src = open(target).read()
notices = (
    '{{if .IsVendor}}\n'
    '<div class="notice" style="margin-bottom:1rem;">You already run a shop — head to <a href="/vendor/products">My Listings</a>.</div>\n'
    '{{end}}\n'
    '{{if .VendorApplicationPending}}\n'
    '<div class="notice" style="margin-bottom:1rem;">Your vendor application is under review. The decision will appear on this page.</div>\n'
    '{{end}}\n')
m = re.search(r'(?s)<form[^>]*action="/vendor/apply".*?</form>', src)
if m and '{{if not .VendorApplicationPending}}' not in src[max(0,m.start()-80):m.start()]:
    wrapped = notices + '{{if not .IsVendor}}{{if not .VendorApplicationPending}}\n' + m.group(0) + '\n{{end}}{{end}}'
    src = src[:m.start()] + wrapped + src[m.end():]
    open(target, "w").write(src)
    print("  ✅ apply template now shows vendor/pending/form states (" + target + ")")
else:
    print("  ℹ️  apply form already wrapped or not found")

print("🧪 Gates: build + vet + template parse + docker...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"],
            ["go","test","./internal/server/...","-run","TestBuildTemplatesSucceedsOnShippedWebTemplates","-count=1"],
            ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
print("  ✅ gates pass")
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build failed"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ rebuilt + restarted")

print("📦 Commit + push...")
subprocess.run(["git","add","web/templates/","internal/server/auth_handlers.go"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    msg = ("ux: remove leftover vendor-CTA text for vendors + apply-page states. "
           "Question text wrapped in {{if not .IsVendor}}; apply page now shows "
           "'already a vendor' or 'application under review' notices via new "
           "AuthData.VendorApplicationPending (vendors.approved lookup in baseData).")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done. Hard-refresh and check all three states.")
