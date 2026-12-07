#!/usr/bin/env python3
import subprocess, sys, re

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

print("🔄 Syncing from GitHub (source of truth)...")
p = run(["git","pull","--ff-only"])
print("  " + (p.stdout or p.stderr).strip().split("\n")[-1])

print("🔎 Current occurrences of the apply CTA:")
g = run(["grep","-rn","-e","Apply to become a vendor","-e","Apply as Vendor","-e","vendor/apply","web/templates/"])
print(g.stdout or "  (none found)")

ANCHOR = re.compile(r'<a[^>]*href="[^"]*apply[^"]*"[^>]*>[^<]*[Vv]endor[^<]*</a>')
BLOCK  = re.compile(r'(?s)([ \t]*<div[^>]*>\s*<p[^>]*>Have something to offer\?</p>.*?</a>\s*</div>)')

changed = []
import glob
for path in glob.glob("web/templates/*.html"):
    src = open(path).read()
    orig = src
    # 1) wrap the homepage CTA block (question + button) as a unit
    if 'Have something to offer?' in src and '{{if not .IsVendor}}' not in src:
        src = BLOCK.sub(lambda m: '{{if not .IsVendor}}\n' + m.group(1) + '\n{{end}}', src, count=1)
    # 2) wrap any remaining bare apply anchors (account quick-links etc.)
    holder = [src]
    def wrap(m):
        pre = holder[0][max(0, m.start()-40):m.start()]
        if '{{if not .IsVendor}}' in pre:
            return m.group(0)
        return '{{if not .IsVendor}}' + m.group(0) + '{{end}}'
    src = ANCHOR.sub(wrap, src)
    if src != orig:
        open(path, "w").write(src)
        changed.append(path)
        print("  ✅ " + path)
if not changed:
    print("  ℹ️  nothing to change")

print("🔎 Resulting snippets:")
for path in changed:
    s = open(path).read()
    i = s.find('{{if not .IsVendor}}')
    while i != -1 and i < len(s):
        print("  --- " + path)
        print(s[i:i+320].replace("\n\n", "\n"))
        i = s.find('{{if not .IsVendor}}', i+1)
        if i > 20000: break

print("🧪 Gates: template parse + docker build + restart...")
t = run(["go","test","./internal/server/...","-run","TestBuildTemplatesSucceedsOnShippedWebTemplates","-count=1"])
if t.returncode != 0:
    print("❌ template parse failed"); print((t.stdout or "")+(t.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build failed"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ rebuilt + restarted")

print("📦 Commit + push...")
subprocess.run(["git","add","web/templates/"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    msg = ("ux: hide 'apply as vendor' CTAs from users who are already vendors. "
           "Homepage block and account quick-link wrapped in {{if not .IsVendor}}, "
           "the same conditional the nav uses for vendor links.")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done. Hard-refresh: vendors no longer see the apply CTA anywhere; customers still do.")
