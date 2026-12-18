#!/usr/bin/env bash
# U-40 compose-level smoke gate: boots the core stack, asserts ingress headers,
# readiness truth, and failure behaviour (redis down => 503; postgres down =>
# app refuses to run). Single source of truth; CI calls this script.
set -euo pipefail
# U-85: no early-exit readers in pipelines — see the extraction sites below.

# U-76: evidence must survive a caller that pipes us through tail. U-73 lost a
# real failure that way: `smoke.sh | tail -6` kept only fail()'s nginx dump and
# discarded the SMOKE FAIL line, so the cause was unrecoverable. Capture the whole
# run to a durable log and make the LAST line carry the reason, so even
# `smoke.sh | tail -1` still yields the diagnosis and the log path.
SMOKE_LOG_DIR="${SMOKE_LOG_DIR:-$HOME/.gotmp}"
mkdir -p "$SMOKE_LOG_DIR" 2>/dev/null || SMOKE_LOG_DIR="$(mktemp -d)"
SMOKE_LOG="$SMOKE_LOG_DIR/smoke-$(date -u +%Y%m%dT%H%M%SZ).log"
: > "$SMOKE_LOG"
SMOKE_MAIN_PID="${BASHPID:-$$}"
exec > >(tee -a "$SMOKE_LOG") 2>&1
_smoke_report() {
  local rc="${1:-0}"
  [ "$rc" = 0 ] && return 0
  [ "${BASHPID:-$$}" = "$SMOKE_MAIN_PID" ] || return 0
  local reason="" i
  for i in 1 2 3 4 5 6 7 8 9 10; do
    reason=$( { grep -h 'SMOKE FAIL' "$SMOKE_LOG" 2>/dev/null || true; } | tail -1 )
    [ -n "$reason" ] && break
    sleep 0.2
  done
  local line
  if [ -n "$reason" ]; then
    line="$reason [rc=$rc] full log: $SMOKE_LOG"
  else
    line="SMOKE FAIL (reason not captured) [rc=$rc] full log: $SMOKE_LOG"
  fi
  printf '%s\n' "$line" >> "$SMOKE_LOG"
  printf '%s\n' "$line"
  return 0
}
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
C() { docker compose "$@"; }
# Probe the IP nginx actually publishes on: dev binds the Whonix interface,
# CI binds loopback. Loopback-only probes against a dev bind return 000.
BIND_IP=$(grep -E '^NGINX_BIND_IP=' .env 2>/dev/null | cut -d= -f2 | tr -d '"' | tr -d "'")
BIND_IP=${BIND_IP:-127.0.0.1}
APPQ() { C ps -q app; }
health() { curl -ks -o /dev/null -w '%{http_code}' "https://$BIND_IP:8443$1"; }
hdrs() { curl -ks -D - -o /dev/null "https://$BIND_IP:8443$1"; }  # GET, not HEAD: chi routes GET only
fail() { echo "SMOKE FAIL: $*" >&2; C logs --tail=40 app nginx >&2 || true; exit 1; }
wait_app() {
  for _ in $(seq 1 90); do
    st=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(APPQ)" 2>/dev/null || echo missing)
    [ "$st" = "healthy" ] && return 0
    sleep 2
  done
  return 1
}
wait_health() {
  for _ in $(seq 1 45); do
    [ "$(health /health)" = "200" ] && return 0
    sleep 2
  done
  return 1
}
nginx_fresh() {
  # nginx keepalive pins the OLD app socket inode after an app recreate;
  # restart it so upstream connections re-resolve, then wait for its health.
  C restart nginx >/dev/null
  for _ in $(seq 1 45); do
    st=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(C ps -q nginx)" 2>/dev/null || echo missing)
    [ "$st" = "healthy" ] && return 0
    sleep 2
  done
  return 1
}
trap '_smoke_rc=$?; C start postgres redis >/dev/null 2>&1 || true; _smoke_report "$_smoke_rc"' EXIT
# U-64: bring postgres up before probing it. On a fresh CI runner nothing is
# running, so `compose exec` failed ("service postgres is not running") and the
# gate died at migration 0001. Only postgres starts here: the app must not boot
# before migrations are applied.
C up -d postgres >/dev/null
pg_ready=0
for _ in $(seq 1 60); do
  if C exec -T postgres pg_isready -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" >/dev/null 2>&1; then pg_ready=1; break; fi
  sleep 2
done
[ "$pg_ready" = "1" ] || fail "postgres never became ready"
if [ "$(C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -tAc "SELECT to_regclass('public.users')")" = "" ]; then
  # U-67: record what we apply, exactly as install.sh does. Without this a
  # CI-built database has an EMPTY ledger and install.sh would re-run every
  # migration against it.
  C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -c "CREATE TABLE IF NOT EXISTS schema_migrations (version bigint PRIMARY KEY, dirty boolean NOT NULL DEFAULT false, applied_at timestamptz NOT NULL DEFAULT now())" >/dev/null || fail "ledger table"
  for f in $(ls db/migrations/*.up.sql | sort); do
    C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -v ON_ERROR_STOP=1 -f - < "$f" >/dev/null || fail "migration $f"
    V=$((10#$(basename "$f" | cut -d_ -f1)))
    C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -c "INSERT INTO schema_migrations(version) VALUES ($V) ON CONFLICT DO NOTHING" >/dev/null || fail "ledger record $f"
  done
fi
# U-156: the runtime LOGIN role's password is NEVER in a migration, and install.sh does
# not run in CI — so set it here or the app cannot authenticate as onionshop_run.
# smoke does NOT source .env into its environment (it uses ${DB_USER:-onionshop}
# defaults), so read the file explicitly. SQL goes via STDIN so the credential never
# lands in the tee'd smoke log. sed -n 1p does not exit early (U-85 SIGPIPE rule).
DBAU=$( { grep -E '^DB_APP_USER=' .env 2>/dev/null || true; } | sed -n 1p | cut -d= -f2 )
DBAP=$( { grep -E '^DB_APP_PASSWORD=' .env 2>/dev/null || true; } | sed -n 1p | cut -d= -f2 )
if [ -n "$DBAU" ] && [ -n "$DBAP" ]; then
  printf "ALTER ROLE %s WITH PASSWORD '%s';\n" "$DBAU" "$DBAP" \
    | C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -v ON_ERROR_STOP=1 -q -f - >/dev/null \
    || fail "runtime role credential"
else
  fail "DB_APP_USER/DB_APP_PASSWORD missing from .env (runtime role cannot authenticate)"
fi
[ -f nginx/ssl/onion.crt ] || bash scripts/gen-certs.sh "$(printf 'a%.0s' $(seq 1 56)).onion" >/dev/null
C up -d postgres redis app nginx
wait_app || fail "app never became healthy"
nginx_fresh || fail "nginx never became healthy"
wait_health || fail "/health not 200 after nginx refresh"
H=$(hdrs /health)
echo "$H" | grep -qi '^X-Health-DB: ok' || fail "db component not ok"
echo "$H" | grep -qi '^X-Health-Redis: ok' || fail "redis component not ok"
# U-207: the wallet component. awk reads a FILE (no pipe), so no SIGPIPE early-exit.
_xm=$(awk -F= '/^XMR_MODE=/{gsub(/["\047]/,"",$2); print $2; exit}' .env 2>/dev/null)
_xm=${_xm:-mock}
_wh=$(echo "$H" | grep -i '^X-Health-Wallet:' | tr -d '\r' | awk '{print $2}' | tr 'A-Z' 'a-z')
case "$_wh" in
  ok|mock|unreachable) : ;;
  *) fail "wallet health header missing or invalid: '$_wh'" ;;
esac
# U-216: the daemon component. wallet-rpc serves get_balance from cache with no
# daemon, so the wallet header alone cannot prove the money path. monerod has a long
# start_period, so wait bounded rather than race it.
_dh=""
for _ in $(seq 1 60); do
  _dh=$(hdrs /health | grep -i '^X-Health-Daemon:' | tr -d '\r' | awk '{print $2}' | tr 'A-Z' 'a-z')
  [ "$_dh" = "ok" ] && break
  sleep 2
done
case "$_dh" in
  ok) : ;;
  unreachable) fail "daemon unreachable (component=$_dh) - the market cannot see payments or broadcast" ;;
  *) fail "daemon health header missing or invalid: '$_dh'" ;;
esac
if [ "$_xm" = "rpc" ] && [ "$_wh" != "ok" ]; then
  fail "wallet unreachable while XMR_MODE=rpc (component=$_wh) — the money read path is down"
fi
P=$(hdrs /)
for h in "Content-Security-Policy: default-src 'self'; script-src 'none'" "X-Frame-Options: DENY" "X-Content-Type-Options: nosniff" "Referrer-Policy: no-referrer" "Cross-Origin-Opener-Policy: same-origin" "Cross-Origin-Embedder-Policy: require-corp" "Permissions-Policy: camera=()"; do
  n=$(echo "$P" | grep -ci "^$h" || true)
  [ "$n" = "1" ] || fail "header '$h' count=$n (want exactly 1)"
done
[ "$(curl -ks -o /dev/null -w '%{http_code}' http://$BIND_IP:8080/)" = "301" ] || fail "clearnet not redirected"
[ "$(curl -ks -o /dev/null -w '%{http_code}' -X TRACE https://$BIND_IP:8443/)" = "405" ] || fail "TRACE not refused"
[ "$(health /.env)" != "200" ] || fail "dotfile served"
U=$(hdrs /uploads/absent.png)
echo "$U" | grep -qi "Content-Security-Policy: default-src 'none'" || fail "uploads CSP missing"
C stop redis >/dev/null
sleep 3
# U-77: ONE request, one consistent snapshot: the status code and the component
# header are read from the SAME response, and both failure messages now carry the
# OBSERVED values. The old probe made two requests and said only "redis component
# not down", which is useless for diagnosing a transient: header=ok, header=absent
# and a non-503 status are three different mechanisms. sleep 3 stays — U-76
# measured the flip at 0.29-0.32s against that 3s budget, so it is not a race.
_rh=$(mktemp)
_rc=$(curl -ks -o /dev/null -D "$_rh" -w '%{http_code}' "https://$BIND_IP:8443/health")
_rs=$(grep -i '^X-Health-Redis:' "$_rh" | tr -d '\r' | awk '{print $2}' | tr 'A-Z' 'a-z')
rm -f "$_rh"
[ "$_rc" = "503" ] || fail "redis down did not flip readiness (status=$_rc)"
[ "$_rs" = "down" ] || fail "redis component not down (header=${_rs:-absent})"
C start redis >/dev/null
wait_app || fail "app did not recover after redis return"
wait_health || fail "readiness did not recover"
# Redis is deliberately non-persistent: the stop/start regression wipes the
# sidecar's published fx:rates quote, leaving the oracle on the labeled default
# until the next 15-min sidecar tick. Restart the sidecar (it publishes on boot)
# and PROVE the live quote returns, so the gate leaves the stack fully ready.
if [ -n "$(C ps -q fx-feed)" ]; then
  C restart fx-feed >/dev/null
  feed_back=0
  for _ in $(seq 1 45); do
    age=$(hdrs /health | grep -i '^X-Health-Feed-Age:' | tr -d '\r' | awk '{print $2}')
    if [ -n "$age" ] && [ "$age" != "none" ]; then feed_back=1; break; fi
    sleep 2
  done
  [ "$feed_back" = "1" ] || fail "fx feed did not republish after redis recovery"
fi
C stop postgres >/dev/null
C restart app >/dev/null
# restart: unless-stopped keeps the container "running" while it fatals in a
# backoff loop, and the SIGTERM drain takes up to 10s. Poll for the proof
# instead of racing a fixed sleep: nothing serves 200 AND the refusal is logged.
refusal_seen=0
for _ in $(seq 1 30); do
  hz=$(health /health || true)
  # U-85: no early-exit readers. `C logs | grep -q` let grep close the pipe, so
  # docker logs took SIGPIPE and pipefail turned a MATCH into a false negative.
  _logs=$(C logs --tail=50 app 2>&1 || true)
  if [ "$hz" != "200" ]; then
    case "$_logs" in
      *"refusing to start without a database"*) refusal_seen=1; break ;;
    esac
  fi
  sleep 2
done
[ "$refusal_seen" = "1" ] || fail "app survived postgres loss or no fail-fast refusal logged"
C start postgres >/dev/null
C restart app >/dev/null
wait_app || fail "app did not recover after postgres return"
nginx_fresh || fail "nginx did not recover after postgres return"
wait_health || fail "final readiness not 200"
# U-46: resolved compose config must be digest-pinned (catches env overrides).
# Local images are exempt by structure: any service with a build section, and
# any service reusing an image a build section produces (fx-feed rides the app
# image). Everything else must carry @sha256:.
UNPINNED=$(C config --format json | python3 -c '
import json,sys
cfg=json.load(sys.stdin)
svcs=cfg.get("services",{})
local={s.get("image","") for s in svcs.values() if s.get("build")}
bad=[]
for name,svc in sorted(svcs.items()):
    img=svc.get("image","")
    if svc.get("build") or img in local: continue
    if "@sha256:" not in img: bad.append(name+": "+(img or "MISSING"))
print("\n".join(bad))
')
[ -z "$UNPINNED" ] || fail "unpinned external images in resolved compose config: $UNPINNED"
# U-41: strongest TLS 1.3 posture, proven by live negotiation, not config grep.
ONION_HOST=$(grep -E '^ONION_HOST=' .env | cut -d= -f2 | tr -d '"' | tr -d "'")
# U-64: an empty ONION_HOST turns the SAN check below into `grep -q "DNS:"`,
# which passes for ANY certificate. Fail loudly instead of proving nothing.
[ -n "$ONION_HOST" ] || fail "ONION_HOST is unset in .env — the SAN assertion would be vacuous"
NEG=$(curl -kv "https://$BIND_IP:8443/health" 2>&1 | grep -o 'TLSv1.3 / [A-Z0-9_]* / [A-Za-z0-9]*' | head -1)
echo "negotiated: $NEG"
echo "$NEG" | grep -q 'TLS_AES_256_GCM_SHA384 / secp384r1' || fail "TLS negotiation not AES-256-GCM/P-384: $NEG"
SAN=$(openssl s_client -connect "$BIND_IP:8443" -servername "$ONION_HOST" </dev/null 2>/dev/null | openssl x509 -noout -ext subjectAltName 2>/dev/null)
echo "$SAN" | grep -q "DNS:$ONION_HOST" || fail "cert SAN does not match ONION_HOST"
CURVE=$(openssl s_client -connect "$BIND_IP:8443" -servername "$ONION_HOST" </dev/null 2>/dev/null | openssl x509 -noout -text 2>/dev/null | grep -o 'NIST CURVE: P-384')
[ -n "$CURVE" ] || fail "cert key not P-384"
# --- U-59 buyer escrow-extension replay -------------------------------------
# Permanent HTTP-level regression for the U-58 money rule: the buyer's
# "extend escrow" form must ADD seven days to the existing deadline (never
# replace it), and a second attempt must leave the row byte-identical. Runs
# against the live stack via vetlib; self-fixtures so an empty DB still fails.
# Requires CAPTCHA_TEXT_ALT=1 in .env (sr-only prompt for solve_captcha).
echo "smoke: buyer escrow-extension replay (U-59)"
if ! grep -q '^CAPTCHA_TEXT_ALT=1' .env 2>/dev/null; then
    echo "smoke: SKIP U-59 replay — CAPTCHA_TEXT_ALT=1 not set in .env" >&2
elif [ ! -f vet/roles.json ]; then
    echo "smoke: SKIP U-59 replay — vet/roles.json fixture absent (CI has no buyer creds)" >&2
else
U59_RC=0
python3 - << 'U59PY' || U59_RC=$?
import os, re, subprocess, sys, datetime, time
sys.path.insert(0, "vet")
from vetlib import Client, load_creds, solve_captcha

BASE, ROLES = load_creds("vet/roles.json")
buyer = ROLES.get("buyer")
if not buyer:
    print("  no buyer role in vet/roles.json"); sys.exit(1)

env = open(".env").read()
def envget(k, d):
    m = re.search(r'^' + k + r'=(.*)$', env, re.M)
    if not m: return d
    v = m.group(1).strip().strip("\"'")
    return v if v else d
U = envget("DB_USER", "onionshop")
N = envget("DB_NAME", "onionshop")
UUID = re.compile(r'[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}')

def raw(q):
    r = subprocess.run(["docker","compose","exec","-T","postgres","psql","-U",U,"-d",N,"-tAc",q],
                       capture_output=True, text=True)
    if r.returncode != 0:
        print("  psql failed:", r.stderr.strip()[:200]); sys.exit(1)
    return r.stdout
def one(q): return raw(q).strip()

c = Client(BASE)
ok, note = c.login(buyer["user"], buyer["pass"], buyer.get("totp_secret"))
if not ok:
    print("  buyer login failed:", note); sys.exit(1)

buyer_id = one(f"SELECT id::text FROM users WHERE username='{buyer['user']}'")
if not buyer_id:
    print("  buyer user not in DB"); sys.exit(1)
vendor_id = one("SELECT id::text FROM vendors WHERE approved LIMIT 1")
if not vendor_id:
    print("  no approved vendor"); sys.exit(1)

oid_raw = raw(f"""INSERT INTO orders (checkout_ref, customer_id, vendor_id, status,
    total_usd_cents, xmr_amount_piconero, shipped_at, auto_release_at, extended)
    VALUES (gen_random_uuid(), '{buyer_id}', '{vendor_id}', 'shipped', 1, 1,
        now(), now() + interval '30 days', false)
    RETURNING id::text""")
m = UUID.search(oid_raw)
if not m:
    print("  fixture insert failed:", oid_raw[:120]); sys.exit(1)
oid = m.group(0)

def cleanup():
    one(f"DELETE FROM messages WHERE thread_id IN (SELECT id FROM threads WHERE order_ref='{oid}')")
    one(f"DELETE FROM threads WHERE order_ref='{oid}'")
    one(f"DELETE FROM ledger_entries WHERE order_id='{oid}'")
    one(f"DELETE FROM orders WHERE id='{oid}'")

def deadline(o):
    v = one(f"SELECT to_char(auto_release_at AT TIME ZONE 'UTC','YYYY-MM-DD HH24:MI:SS.US') FROM orders WHERE id='{o}'")
    return datetime.datetime.strptime(v, "%Y-%m-%d %H:%M:%S.%f")

def extended(o): return one(f"SELECT extended FROM orders WHERE id='{o}'")

fails = []
def check(name, good, detail=""):
    print(("  PASS " if good else "  FAIL ") + name + ((" :: " + detail) if detail else ""))
    if not good: fails.append(name)

try:
    before = deadline(oid)
    pg = c.get("/orders/" + oid)
    check("extend form rendered", pg.status == 200 and f'/orders/{oid}/extend' in pg.body, str(pg.status))
    ans, prompt = solve_captcha(pg.body)
    check("friction prompt solvable", ans is not None, (prompt or "")[:60])
    r, note = c.submit(pg, f"/orders/{oid}/extend")
    if r is None:
        check("extend POST submitted", False, str(note)); sys.exit(1)
    after = deadline(oid)
    delta = (after - before).total_seconds()
    check("deadline moved by exactly +7 days", abs(delta - 7*86400) < 1.0, f"{delta/86400:.4f}d")
    check("deadline never shortened", after > before and after > datetime.datetime.now(datetime.timezone.utc).replace(tzinfo=None) + datetime.timedelta(days=7))
    check("extended flag set", extended(oid) == "t")

    # Second attempt: form is hidden (extended=true), so submit returns None.
    # But a direct POST must still be refused at the handler.
    page2 = c.get("/orders/" + oid)
    csrf2 = re.search(r'name="csrf_token"\s+value="([^"]+)"', page2.body)
    csrf2 = csrf2.group(1) if csrf2 else ""
    r2 = c.post(f"/orders/{oid}/extend", {"csrf_token": csrf2})
    check("second POST refused (400)", r2.status == 400, f"status={r2.status}")
    check("second POST leaves deadline unchanged", deadline(oid) == after)
    check("second POST does not re-flag", extended(oid) == "t")
finally:
    cleanup()

if fails:
    print("  U-59 replay FAILED:", ", ".join(fails)); sys.exit(1)
print("  U-59 replay: extension adds 7 days, refuses a second, state verified")
U59PY
if [ "$U59_RC" != "0" ]; then
  echo "SMOKE FAIL: buyer escrow-extension replay (U-59)" >&2
  exit 1
fi
fi

# --- U-61 migration chain replays from scratch -------------------------------
# The chain must build an EMPTY database. 0028 had been archived out of
# db/migrations while 0029 still read the site_flags table it created, so every
# fresh install and CI replay aborted at 0029. Invisible locally: the boot loop
# above only runs when public.users is absent. Replay into a throwaway database
# on every gate so the chain can never silently rot again.
REPLAY_DB=onionshop_smoke_replay
RU="${DB_USER:-onionshop}"
RN="${DB_NAME:-onionshop}"
C exec -T postgres psql -U "$RU" -d "$RN" -c "DROP DATABASE IF EXISTS $REPLAY_DB" >/dev/null || fail "replay: cannot drop scratch db"
C exec -T postgres psql -U "$RU" -d "$RN" -c "CREATE DATABASE $REPLAY_DB" >/dev/null || fail "replay: cannot create scratch db"
replay_ok=1
for f in $(ls db/migrations/*.up.sql | sort); do
  if ! C exec -T postgres psql -U "$RU" -d "$REPLAY_DB" -v ON_ERROR_STOP=1 -f - < "$f" >/dev/null 2>&1; then
    echo "replay aborted at $f:" >&2
    C exec -T postgres psql -U "$RU" -d "$REPLAY_DB" -v ON_ERROR_STOP=1 -f - < "$f" 2>&1 | tail -4 >&2 || true
    replay_ok=0
    break
  fi
done
if [ "$replay_ok" = "1" ]; then
  RT=$(C exec -T postgres psql -U "$RU" -d "$REPLAY_DB" -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('users','vendors','orders','ledger_entries','site_settings','operator_alerts')")
  [ "$RT" = "6" ] || { echo "replay: core tables present=$RT want 6" >&2; replay_ok=0; }
  SF=$(C exec -T postgres psql -U "$RU" -d "$REPLAY_DB" -tAc "SELECT COALESCE(to_regclass('public.site_flags')::text,'ABSENT')")
  [ "$SF" = "ABSENT" ] || { echo "replay: site_flags survived consolidation" >&2; replay_ok=0; }
fi
C exec -T postgres psql -U "$RU" -d "$RN" -c "DROP DATABASE IF EXISTS $REPLAY_DB" >/dev/null || true
[ "$replay_ok" = "1" ] || fail "migration chain does not replay from scratch"
echo "smoke: migration chain replays from scratch (U-61)"
# U-67: the ledger must reach the newest file. It had silently stopped at 31
# while files ran to 41, so install.sh would re-run ten migrations. Objects
# were verified present before backfilling; this guard stops recurrence.
NEWEST=$(ls db/migrations/*.up.sql | sed 's#.*/##' | cut -c1-4 | sort -n | tail -1)
LEDGER=$(C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -tAc "SELECT COALESCE(max(version),0) FROM schema_migrations" | tr -d '[:space:]')
[ "$((10#$LEDGER))" = "$((10#$NEWEST))" ] || fail "schema_migrations max=$LEDGER but newest migration is $NEWEST (ledger drift)"
echo "smoke: schema ledger at head ($LEDGER)"
# U-69: minor parity was NOT enough. The builder image carried go1.26.12 while
# setup-go resolved the floating "1.26.x" to go1.26.11, so the scanner reported
# five advisories the shipped binary had already fixed. The vuln job must pin an
# EXACT patch, and it must equal the Go version actually embedded in the shipped
# binary — read from the artifact, not inferred from an image tag.
VULN_PIN=$( { sed -n '/^  vuln:/,/^  [a-z]/p' .github/workflows/ci.yml | grep 'go-version:' | sed -E 's/.*go-version: *"([^"]+)".*/\1/' | sed -n 1p; } || true )
[ -n "$VULN_PIN" ] || fail "cannot read the vuln job's go-version"
case "$VULN_PIN" in
  *.x) fail "vuln job uses floating go-version $VULN_PIN — setup-go may resolve an older patch than the builder" ;;
esac
SHIPPED_GO=$(C exec -T app sh -c "grep -ao 'go1\.[0-9]\{1,\}\.[0-9]\{1,\}' /usr/local/bin/onionshop" | tr -d '\r' | sort -uV | tail -1)
[ -n "$SHIPPED_GO" ] || fail "cannot read the Go version embedded in the shipped binary"
[ "$SHIPPED_GO" = "go$VULN_PIN" ] || fail "vuln job scans go$VULN_PIN but the shipped binary is built with $SHIPPED_GO"
echo "smoke: vuln scan toolchain equals shipped binary ($SHIPPED_GO)"
# U-71: the go job must analyse the same stdlib it ships. It was pinned to 1.25
# because golangci-lint v1.64.8 could not parse Go 1.26 export data, so tests ran
# against a different stdlib than the artifact. All three must now agree.
GO_PIN=$( { sed -n '/^  go:/,/^  [a-z]/p' .github/workflows/ci.yml | grep 'go-version:' | sed -E 's/.*go-version: *"([^"]+)".*/\1/' | sed -n 1p; } || true )
[ -n "$GO_PIN" ] || fail "cannot read the go job's go-version"
case "$GO_PIN" in *.x) fail "go job uses floating go-version $GO_PIN" ;; esac
[ "$GO_PIN" = "$VULN_PIN" ] || fail "go job pins go$GO_PIN but vuln job pins go$VULN_PIN"
[ "go$GO_PIN" = "$SHIPPED_GO" ] || fail "go job tests go$GO_PIN but the shipped binary is $SHIPPED_GO"
echo "smoke: go job, vuln job and shipped binary all on $SHIPPED_GO"
# U-73: the assertion must accept its own pin. It was built by prefixing "go1"
# and then appending the full semver, yielding the pattern go1\.1\.26\.12, which
# matched nothing — CI rejected its own correctly installed toolchain and SKIPPED
# the test step. Parity of the pins alone did not catch it, so compare the literal.
ASSERT_GO=$( { sed -n '/^  go:/,/^  [a-z]/p' .github/workflows/ci.yml | grep 'go env GOVERSION' | sed -E 's/.*!= *"(go[^"]+)".*/\1/' | sed -n 1p; } || true )
[ -n "$ASSERT_GO" ] || fail "cannot read the go job toolchain assertion (expected an exact GOVERSION comparison)"
[ "$ASSERT_GO" = "go$GO_PIN" ] || fail "go job asserts $ASSERT_GO but pins go$GO_PIN — the assertion would reject its own toolchain"
echo "smoke: go job toolchain assertion accepts its pin ($ASSERT_GO)"
# U-70: an advisory must be able to fail CI. Under continue-on-error the RUN
# still reported success while the govulncheck STEP failed, which is how a
# red scan hid behind a green tick. Keep the job blocking.
VULN_COE=$( { sed -n '/^  vuln:/,/^  [a-z]/p' .github/workflows/ci.yml | grep 'continue-on-error:' | sed -E 's/.*continue-on-error: *([a-z]+).*/\1/' | sed -n 1p; } || true )
[ "$VULN_COE" != "true" ] || fail "vuln job is informational (continue-on-error: true) — advisories cannot fail CI"
echo "smoke: vuln scan is blocking"
# U-75: the scanner itself must not float. @latest drifts between runs, so a
# green scan would not be reproducible and a red one could not be bisected.
# The vulnerability DB stays live; only the TOOL is pinned.
VULN_TOOL=$( { sed -n '/^  vuln:/,/^  [a-z]/p' .github/workflows/ci.yml | grep 'go install golang.org/x/vuln/cmd/govulncheck@' | sed -E 's/.*govulncheck@([^ "]+).*/\1/' | sed -n 1p; } || true )
[ -n "$VULN_TOOL" ] || fail "cannot read the govulncheck install pin"
echo "$VULN_TOOL" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || fail "govulncheck is not pinned to an exact version (got $VULN_TOOL) — a floating scanner is not reproducible"
echo "smoke: govulncheck pinned to $VULN_TOOL"
# U-89: the external-input parser must not hold app's Redis identity. Sessions
# live in Redis (sess:*), so a default-user credential in fx-feed turns a parser
# bug into admin-session forgery. Categories are banned too: +@connection carries
# client|list and client|kill. Token-based so it holds for scalar OR list commands.
FX_URL=$( { sed -n '/^  fx-feed:/,/^  [a-z]/p' docker-compose.yml | grep "REDIS_URL=" | sed -n 1p; } || true )
[ -n "$FX_URL" ] || fail "cannot read fx-feed REDIS_URL"
case "$FX_URL" in *redis://fxfeed:*) ;; *) fail "fx-feed uses the default Redis user — it can read/write session keys" ;; esac
RB=$( { sed -n '/^  redis:/,/^  [a-z]/p' docker-compose.yml; } || true )
case "$RB" in *"--user"*) ;; *) fail "redis declares no ACL user — confinement would vanish on restart" ;; esac
case "$RB" in *fxfeed*) ;; *) fail "redis declares no fxfeed user" ;; esac
case "$RB" in *"~fx:rates"*) ;; *) fail "fxfeed ACL is not confined to fx:rates" ;; esac
BROAD=$( { printf '%s\n' "$RB" | grep -E '\+@all|\+@connection|\+client([^|]|$)' || true; } | sed -n 1p )
[ -z "$BROAD" ] || fail "fxfeed ACL grants a category or the whole client command: $BROAD"
echo "smoke: fx-feed confined to fx:rates (no session access)"
# U-95: the live-only tests must not skip silently. A silent skip lets a
# regression ship with nobody noticing the test never ran. The dev gate
# records a marker on PASS only (never skip/fail); require it to be fresh.
# CI has no vet fixture, so it announces an explicit SKIP rather than
# pretending to enforce. No early-exit readers in pipelines (U-85).
LIVE_DIR="${ONIONSHOP_LIVE_GATE_DIR:-$HOME/.gotmp/livegate}"
LIVE_MAX_H="${ONIONSHOP_LIVE_GATE_MAX_AGE_H:-24}"
# Drift guard runs in CI too: every recorder call site must be either
# enforced or explicitly announced below, so a NEW live test cannot be
# added with a recorder and silently escape the gate.
# U-241: was a hardcoded count ("= 2"), which detected drift without naming WHAT
# was uncovered. Derive it: every test calling recordLiveGate must appear either in
# the enforced loop below or in an explicit WARNING announcement. awk reads FILES
# (no pipe), so no early-exit SIGPIPE (U-85).
REC_TESTS=$(awk '/^func Test[A-Za-z0-9_]*\(/{n=$2; sub(/\(.*/,"",n)} /recordLiveGate\(t\)/{if(n!="")print n}' internal/server/*_test.go | sort -u)
ENFORCED=$( { sed -n 's/^[[:space:]]*for LT in \(.*\); do$/\1/p' scripts/smoke.sh | sed -n 1p; } || true )
ANNOUNCED=$( { grep -oE 'WARNING Test[A-Za-z0-9_]+' scripts/smoke.sh | awk '{print $2}'; } || true )
# Quoted expansion PRESERVES newlines, so only the first name would ever match.
# Fold them to spaces before the membership test.
COVERED=" $ENFORCED $(printf '%s' "$ANNOUNCED" | tr '\n' ' ') "
for RT in $REC_TESTS; do
  case "$COVERED" in
    *" $RT "*) : ;;
    *) fail "live-gate recorder in $RT is neither enforced nor explicitly announced — a live test would escape the gate" ;;
  esac
done
echo "smoke: live-gate recorders accounted for ($(printf '%s\n' "$REC_TESTS" | wc -l) test(s))"
if [ -f vet/roles.json ] || [ "${ONIONSHOP_REQUIRE_LIVE_VET:-}" = "1" ]; then
  LIVE_NOW=$(date -u +%s)
  # U-237: tracks the IN-PROCESS gate test, which runs in production posture and
  # CI. The live harness test still exists but skips when CAPTCHA_TEXT_ALT=0,
  # and a skip must not satisfy a freshness gate.
  for LT in TestPGPSecondFactorGateInProcess; do
    LF="$LIVE_DIR/$LT.marker"
    [ -f "$LF" ] || fail "$LT has no live-gate marker — it has not passed on this host (run the dev gate)"
    LR=$( { sed -n 's/^result=//p' "$LF" | sed -n 1p; } || true )
    LE=$( { sed -n 's/^epoch=//p' "$LF" | sed -n 1p; } || true )
    LS=$( { sed -n 's/^sha=//p' "$LF" | sed -n 1p; } || true )
    [ "$LR" = "pass" ] || fail "$LT marker result=$LR (want pass)"
    case "$LE" in ''|*[!0-9]*) fail "$LT marker has no numeric epoch" ;; esac
    [ "$LE" -le "$LIVE_NOW" ] || fail "$LT marker is in the future (clock skew)"
    LA=$(( LIVE_NOW - LE ))
    [ "$LA" -le $(( LIVE_MAX_H * 3600 )) ] || fail "$LT last passed $(( LA / 3600 ))h ago (limit ${LIVE_MAX_H}h) — re-run the dev gate"
    if git merge-base --is-ancestor "$LS" HEAD 2>/dev/null; then :; else
      echo "smoke: NOTE $LT marker sha $LS is not an ancestor of HEAD"
    fi
    echo "smoke: $LT passed $(( LA / 60 ))m ago at $(printf %.12s "$LS")"
  done
  echo "smoke: WARNING TestCheckXMRAddressAgainstDaemon did NOT run in this environment — uncovered, NOT protected by the freshness gate"
  echo "smoke: WARNING TestPGPSecondFactorEnforced is NOT freshness-protected — it skips when CAPTCHA_TEXT_ALT=0 (production and CI), so login earning pgp_2fa_ok is UNVERIFIED here"
  echo "smoke: live-gate freshness enforced (limit ${LIVE_MAX_H}h)"
# U-100: .env must be the single source of truth. A literal XMR_WALLET_NAME in
# compose silently overrode .env, so the operator-visible config and the deployed
# wallet disagreed — a trap that already misled a rehearsal probe into measuring
# the wrong wallet. Interpolation only, and .env must carry exactly one value.
WN_LINE=$( { grep -- "- XMR_WALLET_NAME=" docker-compose.yml | sed -n 1p; } || true )
[ -n "$WN_LINE" ] || fail "cannot read the app wallet-name env line"
case "$WN_LINE" in *'${XMR_WALLET_NAME'*) ;; *) fail "XMR_WALLET_NAME is hardcoded in compose — .env is not authoritative" ;; esac
WN_N=$( { grep -c "^XMR_WALLET_NAME=" .env || true; } | sed -n 1p )
[ "$WN_N" = "1" ] || fail ".env carries $WN_N XMR_WALLET_NAME lines (want exactly 1)"
echo "smoke: wallet name comes from .env (single source)"
else
  echo "smoke: SKIP live-gate freshness — no vet fixture here; CI cannot run these tests (dev gate enforces)"
fi
echo "SMOKE PASS: ingress headers, readiness truth, redis/postgres failure behaviour"
