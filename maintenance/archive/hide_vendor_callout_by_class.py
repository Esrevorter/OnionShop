#!/usr/bin/env python3
import subprocess, sys, re, glob

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

print("🔄 Syncing from GitHub...")
p = run(["git","pull","--ff-only"])
print("  " + (p.stdout or p.stderr).strip().split("\n")[-1])

# Target the vendor-callout paragraph by class (reliable, text-independent)
pat = re.compile(r'([ \t]*)<p class="vendor-callout">.*?</p>', re.S)
changed = []
for path in glob.glob("web/templates/*.html"):
    src = open(path).read()
    if 'class="vendor-callout"' not in src:
        continue
    def wrap(m):
        indent = m.group(1)
        if '{{if not .IsVendor}}' in src[max(0, m.start()-40):m.start()]:
            return m.group(0)  # already wrapped
        return indent + '{{if not .IsVendor}}\n' + m.group(0) + '\n' + indent + '{{end}}'
    new = pat.sub(wrap, src)
    if new != src:
        open(path, "w").write(new)
        changed.append(path)
        print("  ✅ " + path)
if not changed:
    print("  ℹ️  nothing to change")

# Bump cache-bust for safety
for path in changed:
    src = open(path).read()
    src, n = re.subn(r'(href="[^"]*?main\.css)\?v=[^"]*"', r'\1?v=20261121d"', src)
    open(path, "w").write(src)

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
    msg = ("ux: hide vendor-callout paragraph for signed-in vendors. "
           "Previous text-match missed the <span> wrapper; now targets "
           "the unique .vendor-callout class directly.")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done. Hard-refresh: 'Have something to offer?' paragraph is gone for vendors.")
