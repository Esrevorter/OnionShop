#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0] + ":" + lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# Overwrite error_render.go with the complete version (includes installGenericErrorRenderer)
open("internal/server/error_render.go", "w").write('''package server

import (
	"net/http"
	"strconv"
)

// genericErrorRenderer is set after templates build; writeGenericError
// dispatches to it so panics surface the branded page. The plain-text fallback
// (nil renderer) is pinned by TestRecoverMiddlewareGeneric500.
var genericErrorRenderer func(w http.ResponseWriter)

// installGenericErrorRenderer is called once templates are built so panics
// surface the branded page_error.html instead of plain text.
func installGenericErrorRenderer(r func(w http.ResponseWriter)) {
	genericErrorRenderer = r
}

// renderStaticError is the dispatch target installed after templates build.
// It reuses the existing page_error.html (which handles 403/404/405/500) with
// an empty AuthData so the branded layout renders without a request context.
func (a *App) renderStaticError(w http.ResponseWriter, code int, msg string) {
	tpl := a.templates["error"]
	if tpl == nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	data := struct {
		AuthData
		ErrorCode    string
		ErrorMessage string
	}{AuthData: AuthData{}, ErrorCode: strconv.Itoa(code), ErrorMessage: msg}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = tpl.ExecuteTemplate(w, "layout", data)
}
''')
print("  ✅ error_render.go rewritten with installGenericErrorRenderer")

# Gates
print("🧪 Gates...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ gates pass, restarted")

# Commit + push
print("📦 Commit + push...")
subprocess.run(["git","add","internal/server/error_render.go"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode == 0:
    print("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(errors): add missing installGenericErrorRenderer to error_render.go"], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        print("❌ push failed"); sys.exit(1)
    print("  ✅ committed + pushed")

print("✅ Item 2 fixed. Continue with the main script or verify branded 500 works.")
