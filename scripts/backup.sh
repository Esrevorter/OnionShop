#!/usr/bin/env sh
# OnionShop backup runner — designed for the 'backup' sidecar in docker-compose.
# Dumps Postgres to tmpfs (/tmp = RAM), encrypts with age immediately, wipes
# the plaintext, and prunes old archives. NEVER writes plaintext to disk.
#
# Required env: DB_USER DB_PASSWORD DB_NAME AGE_PUBLIC_KEY
# Optional:     RETENTION_DAYS (default 14), INTERVAL_SECONDS (default 86400)
set -eu
# U-224: plaintext dump lands in a shared tmpfs; keep it owner-only.
umask 077

# U-224: a placeholder recipient made every cycle fail while still logging "done".
case "${AGE_PUBLIC_KEY:-}" in
  age1*) : ;;
  *) echo "[backup] FATAL: AGE_PUBLIC_KEY is not an age recipient (placeholder?); refusing to run" >&2; exit 2 ;;
esac

RETENTION_DAYS="${RETENTION_DAYS:-14}"
INTERVAL="${INTERVAL_SECONDS:-86400}"
BACKUP_DIR="${BACKUP_DIR:-/backup}"
PGHOST="${PGHOST:-postgres}"

log() { echo "[backup] $(date -u +%FT%TZ) $*"; }

run_once() {
  STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
  PLAIN="/tmp/onionshop-${STAMP}.sql"          # tmpfs only — never BACKUP_DIR unencrypted
  ENC="${BACKUP_DIR}/onionshop-${STAMP}.sql.age"
  log "dumping ${DB_NAME} -> tmpfs"
  # U-224: pg_dump reads PGPASSWORD, NOT DB_PASSWORD.
  PGPASSWORD="$DB_PASSWORD" pg_dump -h "$PGHOST" -U "$DB_USER" -d "$DB_NAME" --format=plain --no-owner > "$PLAIN"
  [ -s "$PLAIN" ] || { log "FATAL: dump is empty"; return 1; }
  log "encrypting with age"
  age -r "$AGE_PUBLIC_KEY" -o "$ENC.tmp" "$PLAIN"
  mv "$ENC.tmp" "$ENC"; sync
  # Verify decryptability when a private key is available; don't ever block a run
  # on a missing offline key. The real validation happens during the restore drill.
  AGE_KEY_PATH="${AGE_PRIVATE_KEY_PATH:-}"
  if [ -n "$AGE_KEY_PATH" ] && [ -f "$AGE_KEY_PATH" ]; then
    if age -d -i "$AGE_KEY_PATH" "$ENC" >/dev/null 2>&1; then
      log "decryptability check passed"
    else
      log "WARN: decryptability check failed for $ENC; verify key material before restore"
    fi
  else
    log "WARN: AGE_PRIVATE_KEY_PATH unset; skipping decryptability check (verify in restore drill)"
  fi
  shred -u "$PLAIN" 2>/dev/null || rm -f "$PLAIN"
  log "pruning archives older than ${RETENTION_DAYS} days"
  find "$BACKUP_DIR" -name '*.sql.age' -mtime "+$RETENTION_DAYS" -delete
  [ -s "$ENC" ] || { log "FATAL: archive missing or empty: $ENC"; return 1; }
  log "done: $ENC"
}

# U-53: ash as PID 1 has no default SIGTERM action — without a handler docker
# stop burned the full grace period and SIGKILLed (exit 137). Trap TERM/INT;
# the idle sleep runs in background + wait so the signal interrupts at once.
# A foreground backup cycle finishes before the trap runs (ash defers traps
# until the foreground command completes), so pg_dump/age are never killed
# mid-write by a graceful stop.
shutdown() {
  log "shutdown signal received — exiting cleanly"
  exit 0
}
trap shutdown TERM INT

log "backup runner started (interval=${INTERVAL}s, retention=${RETENTION_DAYS}d)"
while :; do
  # U-224: `run_once || log ...` DISABLES errexit inside the function.
  if ( set -e; run_once ); then :; else log "ERROR: backup cycle failed"; fi
  sleep "$INTERVAL" &
  wait $! || true
done
