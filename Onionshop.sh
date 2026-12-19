#!/usr/bin/env bash
# Onionshop.sh — operator lifecycle control for the whole OnionShop compose stack.
#
#   ./Onionshop.sh start   [--yes]   up -d, then PROVE readiness + live fx quote
#   ./Onionshop.sh stop    [--yes]   graceful stop; containers + volumes preserved
#   ./Onionshop.sh restart [--yes]   ordered stop -> start (deterministic ordering)
#   ./Onionshop.sh status            running set + live readiness truth
#
# stop/restart require a typed "yes" unless --yes; non-interactive without
# --yes aborts (a stray cron line must never take the market down).
# Overlay/orphan project containers are included in stop/start.
# Never removes volumes (escrow data). Never touches git — publishing stays
# with the gated flow; deploy.py remains pull-only.
# Exit codes: 0 ok | 1 failed/aborted | 2 running but degraded | 3 stopped.
set -euo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

C="docker compose"
YES=0
CMD=""
for arg in "$@"; do
  case "$arg" in
    --yes|-y) YES=1;;
    start|stop|restart|status) CMD="$arg";;
    *) echo "unknown argument: $arg" >&2; exit 1;;
  esac
done
if [ -z "$CMD" ]; then
  echo "Usage: ./Onionshop.sh {start|stop|restart|status} [--yes]" >&2
  exit 1
fi
command -v docker >/dev/null || { echo "docker not found" >&2; exit 1; }

# Published nginx TLS endpoint — same probe surface as scripts/smoke.sh:
# the bind IP from .env (loopback curls return 000 on Whonix), GET only.
BIND_IP=$(grep -E '^NGINX_BIND_IP=' .env | head -1 | cut -d= -f2- | tr -d '"' | tr -d "'")
BIND_IP=${BIND_IP:-127.0.0.1}
HEALTH_URL="https://${BIND_IP}:8443/health"

# U-257: the WALLET decides the network, not a flag you must remember. A restart
# without -f docker-compose.mainnet.yml came back on testnet against a mainnet
# wallet; Monero refused, so it failed closed but the market was silently broken.
# .address.txt is unencrypted and authoritative: 4/8 mainnet, 9/B testnet.
WN=$( { grep -E '^XMR_WALLET_NAME=' .env | sed -n 1p; } || true )
WN=${WN#*=}; WN=$(printf '%s' "$WN" | tr -d '"' | tr -d "'")
WALLET_DIR=$( { grep -o '[^ ]*:/home/monero/wallet_data' docker-compose.yml | sed -n 1p; } || true )
WALLET_DIR=${WALLET_DIR%%:*}
WNET=unknown
if [ -n "$WALLET_DIR" ] && [ -n "$WN" ] && [ -f "$WALLET_DIR/$WN.address.txt" ]; then
  case "$(cut -c1 "$WALLET_DIR/$WN.address.txt")" in
    4|8) WNET=mainnet ;;
    9|B) WNET=testnet ;;
  esac
fi
[ "$WNET" = mainnet ] && C="docker compose -f docker-compose.yml -f docker-compose.mainnet.yml"
echo "network: $WNET (wallet $WN)"

# U-264: a stalled sync is NOT visible in the peer count. monerod kept reporting
# outgoing_connections_count=12 while logged "disconnected from the network", and
# sat frozen for ~3h. The truthful signal is busy_syncing=false WITH
# synchronized=false: not syncing, not synced. Pure classifier so it is testable.
sync_state() {
  case "$1:$2" in
    true:*)      echo synced ;;
    false:true)  echo syncing ;;
    false:false) echo stalled ;;
    *)           echo unknown ;;
  esac
}

nettype_check() {
  local live
  live=$($C exec -T app sh -c 'wget -q -O- -T 10 http://monerod:18089/get_info 2>/dev/null' 2>/dev/null \
         | tr ',' '\n' | sed -n 's/.*"nettype": *"\([a-z]*\)".*/\1/p' | sed -n 1p)
  live=${live:-unreachable}
  echo "daemon nettype: $live (wallet says $WNET)"
  [ "$WNET" = unknown ] && { echo "WARNING: wallet network unknown; not asserting agreement" >&2; return 0; }
  if [ "$live" != "$WNET" ]; then
    echo "FAIL: daemon is on $live but the wallet is $WNET — wrong compose files; use ./Onionshop.sh start" >&2
    return 1
  fi
}


hdrs() { curl -ks -D - -o /dev/null --max-time 10 "$HEALTH_URL" 2>/dev/null | tr -d '\r' || true; }
hcode() { hdrs | awk 'NR==1{print $2}'; }
hval()  { hdrs | grep -i "^$1:" | awk '{print $2}'; }
running() { $C ps --status running -q | wc -l; }

wait_ready() {
  for _ in $(seq 1 60); do
    h=$(hdrs)
    code=$(printf '%s\n' "$h" | awk 'NR==1{print $2}')
    db=$(printf '%s\n' "$h" | grep -i '^x-health-db:' | awk '{print $2}')
    rd=$(printf '%s\n' "$h" | grep -i '^x-health-redis:' | awk '{print $2}')
    if [ "$code" = "200" ] && [ "$db" = "ok" ] && [ "$rd" = "ok" ]; then return 0; fi
    sleep 2
  done
  return 1
}

# Redis is deliberately non-persistent: a full stop/start wipes fx:rates and
# the sidecar only republishes on its ~15-min tick. Restart it (publishes on
# boot) and PROVE the quote returns — leave the stack fully ready (U-44 rule).
ensure_feed() {
  age=$(hval x-health-feed-age)
  if [ -n "$age" ] && [ "$age" != "none" ]; then return 0; fi
  echo "fx quote absent after redis reset — restarting fx-feed (publishes on boot)..."
  $C restart fx-feed >/dev/null 2>&1 || true
  for _ in $(seq 1 45); do
    age=$(hval x-health-feed-age)
    if [ -n "$age" ] && [ "$age" != "none" ]; then return 0; fi
    sleep 2
  done
  return 1
}

confirm() {
  [ "$YES" = "1" ] && return 0
  if [ ! -t 0 ]; then
    echo "refusing to $1 without --yes on a non-interactive terminal" >&2
    return 1
  fi
  printf 'This will %s the WHOLE stack (the market goes down). Type "yes" to continue: ' "$1"
  read -r reply
  [ "$reply" = "yes" ]
}

stop_core() {
  $C stop -t 30
  # compose stop only manages services in the default config. Overlay/orphan
  # project containers (e.g. the rehearsal payer wallet) are listed by ps but
  # skipped by stop — stop them directly so "whole stack" means whole stack.
  for id in $($C ps --status running -q); do
    echo "stopping orphan project container: $id"
    docker stop -t 30 "$id" >/dev/null
  done
  n=$(running)
  if [ "$n" != "0" ]; then echo "FAIL: $n containers still running" >&2; exit 1; fi
  echo "STOPPED: all containers down; volumes (escrow data) preserved."
}

do_start() {
  # U-259: verify the OUTCOME, not just the flags we chose.
  nettype_check || { echo "FAIL: started on the wrong network" >&2; exit 1; }
  $C up -d
  # Restore stopped project containers that live outside the default config
  # (overlay orphans), so a stop/start cycle brings back the full set.
  for id in $($C ps --status exited -q); do
    echo "starting project container outside default config: $id"
    docker start "$id" >/dev/null
  done
  if ! wait_ready; then
    echo "FAIL: stack did not become ready — docker compose logs app" >&2
    exit 1
  fi
  # App recreate makes a new socket inode; nginx keepalive pins the old one.
  $C exec -T nginx nginx -s reload >/dev/null 2>&1 || $C restart nginx >/dev/null
  if ensure_feed; then
    echo "READY: health 200, db/redis ok, feed age $(hval x-health-feed-age)s"
    $C ps
  else
    echo "DEGRADED: market up but no fx quote — checkout fails closed until fx-feed publishes (docker compose logs fx-feed)" >&2
    $C ps
    exit 2
  fi
}

do_status() {
  # U-258: runtime sync + wallet + peer truth. nettype_check runs at startup
  # (derivation from the wallet file); this is the LIVE state. Daemon height,
  # target, synchronized flag, recent wallet scan errors, and the TRUE peer
  # count from the unrestricted port (restricted RPC suppresses peer counts).
  # U-260: grep with NO match exits 1; under set -euo pipefail that killed status
  # before the peer/wallet/health lines ever printed. Tolerate no-match and exec failure.
  SYNC=$( { $C exec -T app sh -c 'wget -q -O- -T 15 http://monerod:18089/get_info 2>/dev/null'; } || true )
  H=$(printf '%s' "$SYNC" | tr ',' '\n' | sed -n 's/.*"height": *\([0-9]*\).*/\1/p' | sed -n 1p)
  TH=$(printf '%s' "$SYNC" | tr ',' '\n' | sed -n 's/.*"target_height": *\([0-9]*\).*/\1/p' | sed -n 1p)
  S=$(printf '%s' "$SYNC" | tr ',' '\n' | sed -n 's/.*"synchronized": *\([a-z]*\).*/\1/p' | sed -n 1p)
  BS=$(printf '%s' "$SYNC" | tr ',' '\n' | sed -n 's/.*"busy_syncing": *\([a-z]*\).*/\1/p' | sed -n 1p)
  ST=$(sync_state "$S" "$BS")
  if [ "$ST" = stalled ]; then
    echo "STALLED: daemon is neither syncing nor synced (busy_syncing=false, synchronized=false)." >&2
    echo "  Peers may be dead despite a non-zero count. Remedy: $C restart monerod" >&2
  fi
  if [ -n "$H" ]; then
    if [ "$S" = true ]; then echo "daemon: synced at $H"
    elif [ -n "$TH" ] && [ "$TH" != "0" ]; then
      PCT=$(( (H * 100) / TH ))
      echo "daemon: syncing $H / $TH (${PCT}%)"
    else echo "daemon: height $H (target unknown)"
    fi
  else echo "daemon: unreachable"
  fi
  # U-261: get_connections has NO "connection_id" field — I guessed it and the count
  # read 0 while blocks were arriving. Use get_info on the UNRESTRICTED port, whose
  # outgoing/incoming counts are the fields actually observed to work.
  UINFO=$( { $C exec -T monero-wallet-rpc sh -c 'wget -q -O- -T 10 http://monerod:18081/get_info 2>/dev/null'; } || true )
  OUT=$(printf '%s' "$UINFO" | tr ',' '\n' | sed -n 's/.*"outgoing_connections_count": *\([0-9]*\).*/\1/p' | sed -n 1p)
  IN=$(printf '%s' "$UINFO" | tr ',' '\n' | sed -n 's/.*"incoming_connections_count": *\([0-9]*\).*/\1/p' | sed -n 1p)
  if [ -n "$OUT" ]; then echo "peers: out=$OUT in=${IN:-0} (unrestricted port)"
  else echo "peers: unavailable (unrestricted port unreachable)"; fi
  ERRS=$( { $C logs --since=10m monero-wallet-rpc 2>/dev/null | grep -ciE 'out_of_hashchain|wallet_internal_error'; } || true )
  if [ "${ERRS:-0}" -gt 0 ]; then echo "wallet errors (last 10m): $ERRS"
  else echo "wallet errors (last 10m): 0"
  fi
  # U-259: advisory-only was not enough — a wrong-network stack must not exit 0.
  nettype_check || { echo "DEGRADED: network mismatch" >&2; exit 2; }
  $C ps
  if [ "$(running)" = "0" ]; then echo "stack is STOPPED"; exit 3; fi
  code=$(hcode)
  db=$(hval x-health-db); rd=$(hval x-health-redis); age=$(hval x-health-feed-age)
  echo "health: HTTP ${code:-unreachable} | db=${db:-?} redis=${rd:-?} feed-age=${age:-?}"
  [ "$ST" = stalled ] && { echo "DEGRADED: blockchain sync stalled" >&2; exit 2; }
  if [ "$code" = "200" ] && [ "$db" = "ok" ] && [ "$rd" = "ok" ]; then
    if [ -n "$age" ] && [ "$age" != "none" ]; then exit 0; fi
    echo "DEGRADED: no live fx quote — checkout fails closed" >&2; exit 2
  fi
  echo "UNHEALTHY: readiness probe failing" >&2; exit 2
}

case "$CMD" in
  start)   do_start;;
  stop)    confirm stop || { echo "aborted; stack untouched"; exit 1; }; stop_core;;
  restart) confirm restart || { echo "aborted; stack untouched"; exit 1; }; stop_core; do_start;;
  status)  do_status;;
esac
