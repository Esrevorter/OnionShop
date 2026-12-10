> **Archived 2026-12-10.** Historical backlog/spec, superseded by `STATUS.md` (consolidated report) and `PRODUCTION_READINESS.md` (live pre-mainnet checklist). Open verification items were carried into PRODUCTION_READINESS.md; nothing here is authoritative anymore.

# FIXME3 — Third-pass audit: logic / operations / security (2026-12-09)

Baseline: origin/main @ f32fc58 (commit-pinned raw fetches; unpinned fetches may be cache-stale).
Format per FIXME.md / FIXME2.md: FINDING -> ACTION -> VERIFY.
Protocol: read live anchors first; every gate recreates money_test from a fresh dump; clean test
env (no .env export); fixtures copied into worktrees; stage ALL drift on retry; prove anchors on
origin/main before ticking; push only on green.

## P0 — secrets / account takeover

- [x] T-01 internal/server/auth_handlers.go handleAccount + pgp_2fa_handlers.go
      handlePGP2FAEnrolSubmit: handleAccount renders `strings.Split(u.BackupCodes, ",")` — the
      column stores SHA-256 HASHES, so users see unusable hashes as "backup codes". The RAW codes
      are put in session key "backup_codes_show" at enrolment and NO code reads or clears that
      key: plaintext single-use secrets persist in sessions.data (Postgres) and Redis for the
      whole session lifetime, and the F-14/N-06 recovery path is unusable in practice.
      ACTION: in handleAccount, pop "backup_codes_show" (read once, then Remove) and render those
      raw codes exactly once; afterwards show only a count / "regenerate" affordance, never the
      hashes. Add a regenerate action (step-up password) that replaces hashes and re-shows once.
      VERIFY: fixme3_t01_test.go — enrol => account shows raw codes once; second GET shows none;
      session blob no longer contains the key; redemption with a shown code succeeds once.

- [x] T-02 internal/server/pgp_2fa_handlers.go handlePGP2FAEnrolSubmit (and /account/pgp/clear,
      implementation pending fetch): enrolment requires only live session + friction; no
      current-password step-up (contrast handlePasswordChange / handleAccountDelete). A hijacked
      session can upload a key and enable 2FA, locking the owner out.
      ACTION: require VerifyPassword(current_password) for enrol, clear and any disable path;
      re-challenge on failure; audit the event.
      VERIFY: fixme3_t02_test.go — enrol/clear without correct current password refused; with it,
      succeeds; audit row written.

## P1 — hardening / consistency

- [x] T-03 internal/server/account_security.go handlePasswordChange: only `len(nw) < 12` checked;
      register enforces 10-128 via ValidatePasswordStrength. Unbounded new_password feeds
      argon2id (64MiB, t=3) per request => CPU/memory amplification on a session-held endpoint.
      ACTION: reuse ValidatePasswordStrength(nw); keep confirm equality check.
      VERIFY: fixme3_t03_test.go — 1MB password rejected before hashing (MemStats delta bounded).

- [x] T-04 internal/server/admin_session_handlers.go handleAdminKillSessions: UUID + honeypot
      only; no AuditAppend and no friction, unlike ban/role paths. Privileged destructive action
      without an audit trail.
      ACTION: AuditAppend(actor, "user", "sessions.kill", "users:"+id, "{}") after success;
      add requireFriction(w, r, "admin") or at least honeypot+CSRF (already global) consistently.
      VERIFY: fixme3_t04_test.go — kill writes an audit row; failure path writes none.

- [x] T-05 internal/server/password.go decodeArgon: `th` scanned as int; negative values pass
      `th == 0` / `th > 16` and uint8(th) wraps (-1 -> 255 threads) from a mutated record.
      ACTION: reject th < 1 in the bounds condition.
      VERIFY: fixme3_t05_test.go — record with t=3,m=65536,p=-1,k=32 fails closed.

- [x] T-06 internal/server/admin_handlers.go handleAdminBanUser: session-kill failure logged
      non-fatal. Mitigated: baseData re-checks status live, so stale sessions are fail-closed.
      ACTION: retry invalidation once and log ALERT (keep non-fatal); document the mitigation.
      VERIFY: fixme3_t06_test.go — ban with failing invalidator still denies privileged requests.

## P2 — hygiene

- [x] T-07 internal/server/product_handlers.go handleProductRemove: skips requireFriction
      (honeypot + CSRF only), inconsistent with create/update.
      ACTION: add requireFriction(w, r, productPurpose) with a fresh challenge on the list page.
      VERIFY: pin test — remove without captcha refused.
- [x] T-08 CSRF token never rotated at login (session token is). SameSite=Strict + HttpOnly make
      this largely theoretical on a single onion origin.
      ACTION: rotate CSRFKey inside RotateOnAuth; re-mint on next GET.
      VERIFY: pin test — post-login CSRF token differs from pre-login.
- [x] T-09 Password-change floor 12 vs register floor 10: divergent policy strings.
      ACTION: single source of truth (ValidatePasswordStrength) with per-context message.
      VERIFY: pin test — both paths call the same validator.
- [x] T-10 internal/server/account_security.go handleAccountDelete: username rewrite
      'deleted_'||left(id::text,8) can collide => 500 instead of graceful retry.
      ACTION: append full id or retry with suffix on unique violation.
      VERIFY: pin test — forced collision still deletes and invalidates.

## Verification tasks (no claims until fetched)

- [x] V3-01 Fetch + audit: RotateOnAuth implementation; handlePGPUpload / handlePGPClear;
      verifyPGPResponse / sealPGPChallenge / newPGPChallenge (constant-time compare? nonce reuse?).
- [ ] V3-02 captcha.go Issue/mint path in full (binding MAC domains, TTL, burn-on-issue semantics).
- [ ] V3-03 ratelimit.go in full (sliding window correctness, global bucket, fail-closed paths).
- [ ] V3-04 admin_ticket_handlers.go / admin_dispute_handlers.go authz + settlement guards.
- [ ] V3-05 order_actions.go in full (ship/release/refund transitions vs state machine).
- [x] V3-06 escrow state-machine file (Apply/Event table) — illegal transitions, terminal states.
- [x] V3-07 cmd/onionshop-fx, cmd/onionshop-thumbs, internal/store/db.go, cmd/onionshop/main.go
      bind gate (ONIONSHOP_NET_NEVER), pool sizing/timeouts.

## Verified sound this pass — do not "fix"

Cookie flags (HttpOnly, SameSite=Strict, Path=/); CSRF double-submit constant-time hash compare
with safe-method exemption; argon2id envelope + parameter caps + dummy-verify timing equalization;
password change / delete require current password and propagate invalidation errors; messaging
participant checks + audience-scoped message SQL; review ownership + edit window; withdrawal
request serializable tx + advisory lock + outstanding reserve; withdrawal review FOR UPDATE with
terminal-state guard; dispute adapter party guard + execrows semantics; product edit/remove
ownership scoping.

## FIXME3 closure

All T-01..T-10 applied; step-up scoped to enrol+clear; legacy clear pin sends current_password; fresh-clone gate + rehearsal green.

## V3 pass additions

- [x] T-11 admin_dispute_handlers.go: duplicate paid_at CASE (backslash-mangled) cancelled the stamp; ledger posts now on moneyCtx with failures aborting the commit.
- [x] T-12 order_actions.go handleOrderRelease: open-dispute count scan now fail-closed.
- [x] V3-02 captcha Issue/Burn/bindingMAC audited: domain-separated HMACs, 5m TTL, single-use burn, memory mirror fallback. Sound.
- [x] V3-03 ratelimit audited: atomic Lua sliding window, hashed identities, global anon cap, documented fail-closed writes / fail-open reads. Sound.
- [x] V3-04 admin_dispute authz (mod/admin + friction + reason bounds) sound; settlement defects fixed as T-11.
- [x] V3-05 order_actions ship/release/cancel guards sound except T-12 (fixed); release credits vendor before state flip on moneyCtx.
- [x] V3-01 remainder: newPGPChallenge/sealPGPChallenge/verifyPGPResponse live outside pgp.go — still unfetched.
- [ ] V3-06 escrow state machine file; V3-07 cmd sidecars / db.go / bind gate.

## V3 closure (f144382)

V3-01 pgp_2fa.go: 32-byte CSPRNG challenge, domain prefix inside plaintext, constant-time compare, encryption-capability check. Sound.
V3-06 escrow.go: complete legal graph, terminal states empty, idempotent PaymentConfirmed replay, overpay never auto-advances. Sound.
V3-07 cmd/onionshop-fx: quote plausibility + cross-rate bounds, 25s/30s timeouts, 2h TTL, no secret logging. cmd/onionshop-thumbs: extension whitelist + _thumb skip + decode ceiling. cmd/onionshop: resolveAddr loopback-only with explicit ONIONSHOP_NET_NEVER opt-in; store.go pool 8/1 conns, 1h lifetime, 10s connect+ping fail-fast; Redis 3s timeouts, noeviction documented. Sound.
Operational note (not a defect): ONIONSHOP_SECURE_COOKIES defaults true; plain-HTTP onion deployments must set it false (compose does) or browsers drop the session cookie.

FIXME3 fully closed: T-01..T-12 + V3-01..V3-07.
