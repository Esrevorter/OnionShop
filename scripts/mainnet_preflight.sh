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

echo "== rehearsal features (AssertStartupSafety refuses mainnet if ANY is on) =="
XM=$(awk -F= '/^XMR_MODE=/{gsub(/["\047]/,"",$2); print $2; exit}' .env 2>/dev/null)
if [ "${XM:-}" = "rpc" ]; then ok "XMR_MODE=rpc"; else bad "XMR_MODE=${XM:-unset}; the MOCK provider fakes payouts"; fi
TA=$(awk -F= '/^CAPTCHA_TEXT_ALT=/{gsub(/["\047]/,"",$2); print $2; exit}' .env 2>/dev/null)
if [ "${TA:-0}" = "1" ]; then
  bad "CAPTCHA_TEXT_ALT=1 — machine-readable answers; startup REFUSES on mainnet. Set 0 (note: vetlib solve_captcha depends on it)"
else ok "CAPTCHA_TEXT_ALT off"; fi
for k in SESSION_HASH_KEY PANIC_SENTENCE CANARY_PGP_PUBKEY; do
  v=$(awk -F= -v K="$k" '$1==K{sub(/^[^=]*=/,""); print; exit}' .env 2>/dev/null)
  if [ -n "$v" ]; then ok "$k set"; else bad "$k absent/empty"; fi
done

echo "== backups actually exist =="
AK=$(awk -F= '/^AGE_PUBLIC_KEY=/{sub(/^[^=]*=/,""); print; exit}' .env 2>/dev/null)
case "$AK" in
  age1*) ok "AGE_PUBLIC_KEY is an age recipient" ;;
  *) bad "AGE_PUBLIC_KEY is not an age recipient - backups cannot encrypt" ;;
esac
# U-243: preflight runs with the stack DOWN, so exec into backup cannot work.
BIMG=$(docker compose --profile rehearsal config --format json 2>/dev/null | python3 -c "
import json,sys
print(json.load(sys.stdin)['services']['backup'].get('image') or 'onionshop-backup')")
NB=$(docker run --rm -v onionshop_backup_data:/backup "$BIMG" sh -c 'ls /backup/*.sql.age 2>/dev/null | wc -l' 2>/dev/null | tr -d ' \r')
if [ "${NB:-0}" -ge 1 ]; then ok "$NB encrypted archive(s) present"; else bad "no backup archives exist"; fi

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
# U-243: the host dir is DERIVED from compose. It previously checked
# /mnt/secure_monero/$NAME.keys and .../wallet_data/$NAME.keys, neither of which is
# the bind source, so it reported a false blocker even when the file was present.
WN=$(awk -F= '/^XMR_WALLET_NAME=/{sub(/^[^=]*=/,""); print; exit}' .env 2>/dev/null); WN=${WN:-escrow2}
WDIR=$(docker compose --profile rehearsal config --format json 2>/dev/null | python3 -c "
import json,sys
s=json.load(sys.stdin)['services']['monero-wallet-rpc']
c=s.get('command'); c=c.split() if isinstance(c,str) else c
wd=c[c.index('--wallet-dir')+1]
print(next((v.get('source') for v in (s.get('volumes') or []) if v.get('target')==wd), ''))")
if [ -z "$WDIR" ]; then
  bad "cannot derive the wallet bind source from compose"
elif [ -f "$WDIR/$WN.keys" ]; then
  ok "wallet file $WDIR/$WN.keys present"
  # The address file is unencrypted, so this is a real mainnet check, not a guess.
  if [ -f "$WDIR/$WN.address.txt" ]; then
    AP=$(cut -c1-1 "$WDIR/$WN.address.txt")
    AL=$(tr -d '\n' < "$WDIR/$WN.address.txt" | wc -c)
    case "$AP" in
      4|8) ok "address starts with '$AP' (mainnet), $AL chars — COMPARE IT TO YOUR PAPER RECORD" ;;
      *)   bad "address starts with '$AP' — that is NOT mainnet (testnet starts 9/B). Wrong wallet file." ;;
    esac
  else
    bad "$WN.address.txt absent — cannot verify the network; re-copy it from the ceremony"
  fi
else
  bad "no $WDIR/$WN.keys — copy it from the offline ceremony, chown 1000:1000, chmod 600"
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
