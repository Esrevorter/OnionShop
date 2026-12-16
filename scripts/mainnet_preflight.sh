#!/usr/bin/env bash
# U-205: run BEFORE the mainnet cutover. Read-only; exits nonzero on any blocker.
set -uo pipefail
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
fail=0
bad(){ echo "  BLOCKER: $*"; fail=1; }
ok(){ echo "  ok: $*"; }

echo "== confirmations =="
C=$(grep -E '^XMR_CONFIRMATIONS_REQUIRED=' .env | cut -d= -f2 | tr -d '"'"'"'')
C=${C:-0}
if [ "$C" -ge 10 ] 2>/dev/null; then ok "XMR_CONFIRMATIONS_REQUIRED=$C"; else bad "XMR_CONFIRMATIONS_REQUIRED=$C (<10); main.go hard-fails on mainnet"; fi

echo "== override argv =="
if [ -f docker-compose.mainnet.yml ]; then
  A=$(docker compose -f docker-compose.yml -f docker-compose.mainnet.yml config --format json 2>/dev/null \
      | python3 -c 'import json,sys; c=json.load(sys.stdin)["services"]["monerod"]["command"]; c=c.split() if isinstance(c,str) else c; print(" ".join(c))')
  case "$A" in *--testnet*|*--offline*|*--fixed-difficulty*|*--start-mining*) bad "rehearsal flags present in mainnet argv";; *) ok "no rehearsal flags";; esac
  case "$A" in *"--proxy"*) ok "--proxy present";; *) bad "--proxy missing: no Tor routing";; esac
  case "$A" in *"--tx-proxy"*) ok "--tx-proxy present";; *) bad "--tx-proxy missing: tx origin not decoupled";; esac
else
  bad "docker-compose.mainnet.yml absent"
fi

echo "== Tor SOCKS =="
TS=$(grep -E '^TOR_SOCKS=' .env | cut -d= -f2 | tr -d '"'"'"''); TS=${TS:-10.152.152.10:9050}
H=${TS%%:*}; P=${TS##*:}
if timeout 5 bash -c "cat < /dev/null > /dev/tcp/$H/$P" 2>/dev/null; then ok "SOCKS $TS reachable"; else bad "SOCKS $TS unreachable"; fi

echo "== mainnet wallet file (operator-created; this script never creates keys) =="
WN=$(grep -E '^XMR_WALLET_NAME=' .env | cut -d= -f2 | tr -d '"'"'"''); WN=${WN:-escrow2}
if [ -f "/mnt/secure_monero/$WN.keys" ] || [ -f "/mnt/secure_monero/wallet_data/$WN.keys" ]; then
  ok "wallet file $WN present — VERIFY it is mainnet and its address is yours"
else
  bad "no wallet file for XMR_WALLET_NAME=$WN; the ceremony must create it offline"
fi

echo "== disk for a mainnet pruned sync =="
AV=$(df -BG --output=avail /mnt/secure_monero 2>/dev/null | tail -1 | tr -dc '0-9')
if [ -n "${AV:-}" ] && [ "$AV" -ge 80 ]; then ok "${AV}G free on /mnt/secure_monero"; else bad "only ${AV:-?}G free; a mainnet pruned sync needs far more"; fi
RAV=$(df -BG --output=avail / | tail -1 | tr -dc '0-9')
if [ "${RAV:-0}" -ge 5 ]; then ok "${RAV}G free on root"; else bad "only ${RAV}G free on root; Docker needs headroom"; fi

echo "== rehearsal profile must NOT be active =="
if docker compose --profile rehearsal ps --format '{{.Service}}' 2>/dev/null | grep -q '^payer-wallet$'; then
  bad "payer-wallet is running; do not pass --profile rehearsal on mainnet"
else ok "payer-wallet not running"; fi

[ "$fail" = 0 ] && echo "PREFLIGHT PASS" || { echo "PREFLIGHT FAIL"; exit 1; }
