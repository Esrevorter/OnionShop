#!/usr/bin/env bash
# U-40 compose-level smoke gate: boots the core stack, asserts ingress headers,
# readiness truth, and failure behaviour (redis down => 503; postgres down =>
# app refuses to run). Single source of truth; CI calls this script.
set -euo pipefail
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
trap 'C start postgres redis >/dev/null 2>&1 || true' EXIT
if [ "$(C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -tAc "SELECT to_regclass('public.users')")" = "" ]; then
  for f in $(ls db/migrations/*.up.sql | sort); do
    C exec -T postgres psql -U "${DB_USER:-onionshop}" -d "${DB_NAME:-onionshop}" -v ON_ERROR_STOP=1 -f - < "$f" >/dev/null || fail "migration $f"
  done
fi
[ -f nginx/ssl/onion.crt ] || bash scripts/gen-certs.sh "$(printf 'a%.0s' $(seq 1 56)).onion" >/dev/null
C up -d postgres redis app nginx
wait_app || fail "app never became healthy"
nginx_fresh || fail "nginx never became healthy"
wait_health || fail "/health not 200 after nginx refresh"
H=$(hdrs /health)
echo "$H" | grep -qi '^X-Health-DB: ok' || fail "db component not ok"
echo "$H" | grep -qi '^X-Health-Redis: ok' || fail "redis component not ok"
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
[ "$(health /health)" = "503" ] || fail "redis down did not flip readiness"
hdrs /health | grep -qi '^X-Health-Redis: down' || fail "redis component not down"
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
  if [ "$hz" != "200" ] && C logs --tail=50 app 2>&1 | grep -q "refusing to start without a database"; then
    refusal_seen=1
    break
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
NEG=$(curl -kv "https://$BIND_IP:8443/health" 2>&1 | grep -o 'TLSv1.3 / [A-Z0-9_]* / [A-Za-z0-9]*' | head -1)
echo "negotiated: $NEG"
echo "$NEG" | grep -q 'TLS_AES_256_GCM_SHA384 / secp384r1' || fail "TLS negotiation not AES-256-GCM/P-384: $NEG"
SAN=$(openssl s_client -connect "$BIND_IP:8443" -servername "$ONION_HOST" </dev/null 2>/dev/null | openssl x509 -noout -ext subjectAltName 2>/dev/null)
echo "$SAN" | grep -q "DNS:$ONION_HOST" || fail "cert SAN does not match ONION_HOST"
CURVE=$(openssl s_client -connect "$BIND_IP:8443" -servername "$ONION_HOST" </dev/null 2>/dev/null | openssl x509 -noout -text 2>/dev/null | grep -o 'NIST CURVE: P-384')
[ -n "$CURVE" ] || fail "cert key not P-384"
echo "SMOKE PASS: ingress headers, readiness truth, redis/postgres failure behaviour"
