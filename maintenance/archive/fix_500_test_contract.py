#!/usr/bin/env python3
import subprocess, sys, os, re, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0] + ":" + lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

print("🔄 git pull...")
run(["git", "pull", "--ff-only"])

P = "internal/server/middleware_test.go"
src = open(P).read()

L = []
A = L.append
A("func TestRecoverMiddlewareGeneric500(t *testing.T) {")
A("\tprev := genericErrorRenderer")
A("\tgenericErrorRenderer = nil")
A("\tdefer func() { genericErrorRenderer = prev }()")
A("\tapp := &App{}")
A("\tmw := app.recoverMiddleware()(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {")
A("\t\tpanic(\"secret internal detail: password=hunter2\")")
A("\t}))")
A("\trec := httptest.NewRecorder()")
A("\tmw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, \"/boom\", nil))")
A("\tif rec.Code != http.StatusInternalServerError {")
A("\t\tt.Fatalf(\"panic handler code = %d, want 500\", rec.Code)")
A("\t}")
A("\tbody := rec.Body.String()")
A("\tif strings.Contains(body, \"hunter2\") || strings.Contains(body, \"goroutine\") {")
A("\t\tt.Errorf(\"panic detail leaked to client: %q\", body)")
A("\t}")
A("\tif body != \"internal error\\n\" {")
A("\t\tt.Errorf(\"body = %q, want generic\", body)")
A("\t}")
A("}")
A("")
A("// TestRecoverMiddlewareBranded500 pins the dispatch contract: once templates")
A("// install a renderer, panics surface the branded page — still with zero")
A("// panic detail leakage (SECURITY_AND_OPSEC.md §1).")
A("func TestRecoverMiddlewareBranded500(t *testing.T) {")
A("\tprev := genericErrorRenderer")
A("\tgenericErrorRenderer = func(w http.ResponseWriter) {")
A("\t\tw.Header().Set(\"Content-Type\", \"text/html; charset=utf-8\")")
A("\t\tw.WriteHeader(http.StatusInternalServerError)")
A("\t\t_, _ = w.Write([]byte(\"<!DOCTYPE html><title>Error 500</title>branded\"))")
A("\t}")
A("\tdefer func() { genericErrorRenderer = prev }()")
A("\tapp := &App{}")
A("\tmw := app.recoverMiddleware()(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {")
A("\t\tpanic(\"secret internal detail: password=hunter2\")")
A("\t}))")
A("\trec := httptest.NewRecorder()")
A("\tmw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, \"/boom\", nil))")
A("\tif rec.Code != http.StatusInternalServerError {")
A("\t\tt.Fatalf(\"panic handler code = %d, want 500\", rec.Code)")
A("\t}")
A("\tbody := rec.Body.String()")
A("\tif strings.Contains(body, \"hunter2\") || strings.Contains(body, \"goroutine\") {")
A("\t\tt.Errorf(\"panic detail leaked to client: %q\", body)")
A("\t}")
A("\tif !strings.Contains(body, \"branded\") {")
A("\t\tt.Errorf(\"body = %q, want branded page\", body)")
A("\t}")
A("}")
NEW = "\n".join(L) + "\n"

pat = re.compile(r'func TestRecoverMiddlewareGeneric500\(t \*testing\.T\) \{.*?\n\}\n', re.S)
if not pat.search(src):
    print("❌ test function not found"); sys.exit(1)
src = pat.sub(lambda m: NEW, src, count=1)
open(P, "w").write(src)
print("  ✅ test rewritten: generic contract + branded contract, order-independent")

print("🧪 Full test suite...")
g = run(["go", "test", "./internal/server/...", "-count=1"])
if g.returncode != 0:
    print("❌ tests failed"); print((g.stdout or "") + (g.stderr or "")); sys.exit(1)
print("  ✅ all tests pass")
g = run(["go", "vet", "./internal/server"])
if g.returncode != 0:
    print("❌ vet"); print((g.stdout or "") + (g.stderr or "")); sys.exit(1)

print("📦 Commit + push...")
subprocess.run(["git", "add", P], check=True)
if subprocess.run(["git", "diff", "--cached", "--quiet"]).returncode != 0:
    msg = ("test(500): pin both error contracts after branded page. Generic500 resets the "
           "package-level renderer to nil (order-independent) and asserts the plain-text "
           "fallback; new Branded500 asserts dispatch to the styled page. Both keep the "
           "zero-leakage assertions from SECURITY_AND_OPSEC.md §1.")
    subprocess.run(["git", "commit", "-m", msg], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        print("❌ push"); sys.exit(1)
    print("  ✅ committed + pushed")
print("✅ Done — test suite green with branded 500 in place.")
