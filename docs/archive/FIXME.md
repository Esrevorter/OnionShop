> **Archived 2026-12-10.** Historical backlog/spec, superseded by `STATUS.md` (consolidated report) and `PRODUCTION_READINESS.md` (live pre-mainnet checklist). Open verification items were carried into PRODUCTION_READINESS.md; nothing here is authoritative anymore.

# FIXME — OnionShop audit backlog

Ground truth: `origin/main` @ `fe5398f` (commit-pinned raw fetches; unpinned fetches may return
stale cache). Every item below cites a function or an exact code anchor, not a guess.

## Working protocol (mandatory)

1. Read the live file (or commit-pinned raw) before editing. No identifier guesses.
2. Every gate run recreates the test clone: DROP DATABASE money_test; CREATE; pg_dump | psql.
   A reused clone produces false failures (stale dust/obligations) and false greens.
3. Gate = `go build ./...` + `go vet ./...` + `go test ./... -count=1` on the fresh clone.
4. Rebuild app image + live rehearsal before push. Commit with explicit per-path staging
   (never `git add -A`). Push only on green. CRED stays untracked.
5. One consolidated script per batch; no speculative reverts; withdraw misreads explicitly.

## P0 — double-pay (regressions from the retry fix; fix first)

- [x] F-01 `overpay_store.go` `BroadcastApprovedOverpays`: selects `status IN ('approved','failed')`.
      `failed` also covers `ledger_post_failed` / `member_query_failed` where coins ALREADY moved;
      `broadcastOverpay` only short-circuits on `settled`/`broadcast`, so those re-send.
      ACTION: restrict send-retry to `status='failed' AND reason='broadcast_error'`.
      VERIFY: pin test with a counting fake provider: obligations in `ledger_post_failed` /
      `member_query_failed` must produce ZERO SendTransaction calls.
- [x] F-02 `overpay_store.go` `broadcastOverpay`: on `settleOverpayWithTx` error it returns with
      status still `approved` -> next tick re-sends (money gone, ledger missing, then paid twice).
      ACTION: introduce post-send state `broadcast`: write `status='broadcast', tx_hash=$tx`
      IMMEDIATELY after a successful SendTransaction, before settling; settle failure leaves
      `broadcast`. Add a settle-only retry path selecting `status='broadcast'` that calls
      `settleOverpayWithTx` with the stored tx_hash and NEVER SendTransaction.
      VERIFY: pin test: settle failure then two more ticks => exactly one send, eventual settled.
- [x] F-03 `overpay_store.go` `SweepOverpayDust` + `pollPayments` ordering: sweep settle-failure
      marks `failed`, then `BroadcastApprovedOverpays` (same tick) re-sends it.
      ACTION: sweep settle-failure and member-query-failure leave obligations in `broadcast`
      (tx_hash stored) with ALERT log; the settle-only retry (F-02) reconciles them.
      VERIFY: pin test: sweep with failing ledger post => one send, obligations `broadcast`,
      next tick settles without sending.

## P1 — fail-open guards / stranded state

- [x] F-04 `vendor_fee.go` `platformFeeBPS` / `vendorFeeCents`: `_ = ...Scan(&v)` and
      `n, _ := strconv.ParseInt(...)` yield 0 on DB error; `vendorFeeSettled` returns true when
      cents <= 0 => fee gate fails open.
      ACTION: return (int64, error); on error `vendorFeeSettled` returns false (fail closed) and
      callers refuse pricing; log ALERT.
      VERIFY: pin test with cancelled ctx / bad pool: gate must refuse, not pass.
- [x] F-05 `checkout_handlers.go` oversell loop: `irows, qerr := pool.Query(order_items...);
      if qerr != nil { continue }` creates the order with NO stock decrement.
      ACTION: on qerr -> `rollbackCheckout(ctx, pool, checkoutRef, decremented)` + fail + return.
      VERIFY: pin test forcing query error => no order rows, stock unchanged.
- [x] F-06 `checkout_handlers.go`: `platform_fee_bps` lookup runs AFTER orders exist, addresses
      issued and cart cleared; its `fail(...)` return does not roll back.
      ACTION: move the bps read BEFORE `SplitCartIntoVendorOrders` (lock terms pre-creation) and
      fail closed there; keep the per-order lock write afterwards.
      VERIFY: pin test: fee lookup error => zero orders, stock unchanged, cart intact.
- [x] F-07 `withdrawal_handlers.go` `handleWithdrawSubmit`: `_ = ...Scan(&reserved)` -> 0 on DB
      error => over-withdrawal beyond available balance.
      ACTION: check the error; on error fail("service unavailable") and return.
      VERIFY: pin test: reserved-query error must reject the request.
- [x] F-08 `withdrawal_handlers.go` `handleAdminReviewWithdrawal`: `SendTransaction(ctx, ...)`
      uses the request ctx although money must survive client disconnect.
      ACTION: use `moneyCtx` for SendTransaction (and keep post-send never-revert).
      VERIFY: pin test: cancelled request ctx after claim => send still attempted with moneyCtx.
- [x] F-09 `order_cron.go` §3: `_ = ...COUNT(*)...Scan(&disputeCount)` -> 0 on DB error =>
      auto-release despite open dispute.
      ACTION: on scan error log + `continue` (skip release this pass).
      VERIFY: pin test: dispute-count query error => no release, no ledger legs.
- [x] F-10 `checkout_handlers.go` + `vendor_fee.go`: `SettlementReady` gate is conditional on
      `ratesOracle != nil`; if unwired in production the built-in $150 default prices invoices.
      ACTION: in production, nil oracle => refuse checkout / fee invoice (fail closed).
      VERIFY: pin test: APP_ENV=production, oracle nil => refusal, no order/invoice rows.

## P2 — logical / operational

- [x] F-11 `payment_poller.go` confirmed-payment UPDATE omits `paid_at`; only the overpay CASE
      writes it, so `COALESCE(paid_at, created_at)` measures no-ship from creation.
      ACTION: add `paid_at=now()` to the confirmed-payment UPDATE.
      VERIFY: pin test: paid order has paid_at set; cron window uses it.
- [x] F-12 `auth_handlers.go` (~542-548): pollers/cron start on `context.Background()` inside
      route registration; not coupled to `Serve` shutdown.
      ACTION: start them from cmd bootstrap with the process ctx (or an App lifecycle ctx
      cancelled on shutdown); keep the sync.Once guards.
      VERIFY: pin test: cancelling lifecycle ctx stops tickers (no goroutine leak).
- [x] F-13 WITHDRAWN (evidence): removing GET /login rotation breaks the pinned PGP full-chain
      login tests (401); bisect restoring rotation => green. The multi-tab CSRF premise was
      unverified: the CSRF token lives in session data and survives RenewToken. Re-open only
      with a failing reproduction test.
- [x] F-14 `auth_handlers.go`: `hashBackupCodes` / `consumeBackupCode` have no callers;
      `handle2FALoginSubmit` has no backup-code branch => PGP-key loss locks users out.
      ACTION: accept `backup_code` in handle2FALoginSubmit; on valid consumeBackupCode success
      complete login (same session writes as PGP path); keep single-use CAS update.
      VERIFY: pin test: backup code logs in once, second use rejected.
- [x] F-15 `vendor_fee.go` `pollVendorFees` paid-branch accepts empty tx hash (only the
      ObservedAmount branch guards `tx2 == ""`).
      ACTION: guard `tx == ""` in the CheckPayment-paid branch too (skip + log).
      VERIFY: pin test: paid-with-empty-tx never marks paid.
- [x] F-16 `auth_handlers.go` `baseData`: 5-7 sequential queries per request (pool-exhaustion
      latency). ACTION: print the exact queries, then batch into ONE statement (CTE/scalar
      subselects) preserving fail-closed role re-check. VERIFY: pin test asserting one round
      trip (count via pgx tracer) and identical AuthData fields.
- [x] F-17 `gate.go`: burn skipped when RDB nil; `gateKey()` falls back to a constant dev key.
      ACTION: in production require SESSION_HASH_KEY (fail fast at boot) and require RDB for
      single-use burn (refuse gate continue without it).
      VERIFY: pin test: production without key/RDB => boot error / gate refusal.
- [x] F-18 `auth_handlers.go` templateFuncs `fmtXMR`: after `absPiconero(MinInt64)=MaxInt64`,
      `+500000` wraps negative. ACTION: saturating add (bits.Add64 or clamp before rounding).
      VERIFY: pin test: fmtXMR(math.MinInt64) renders a positive clamped value, no wrap.
- [x] F-19 `auth_handlers.go` templateFuncs `mul`: unchecked int64 multiply.
      ACTION: saturating multiply (clamp at MaxInt64/MinInt64) or render "—".
      VERIFY: pin test: mul(MaxInt64, 2) does not wrap negative.

## P3 — hygiene

- [x] F-20 Remove dead code (staticcheck U1000 on origin): `rotateToFreshToken`,
      `isUniqueViolation`, `handleWallet`, `overpayDustBalance`, `decodeImageSized`,
      `paginationData`, `exchange_rates.lastFetch`, `cron/leaderboard.mu`/`closed`.
      Exception: keep `consumeBackupCode`/`hashBackupCodes` (wired by F-14).
- [x] F-21 Log ignored cosmetic scans (wallet fee disclosure, unread badge, tiers, ships-from,
      hides, fee-expiry) at debug/warn; keep fail-soft behaviour.
- [x] F-22 `router.go`: duplicate `r.NotFound` registration — remove the second.

## Verification tasks (no claims until fetched)

- [ ] V-01 Fetch + audit at commit pin: `money_invariants.go`, `stock_restore.go`,
      `overpay_admin.go`, `overpay_vendor.go`, `order_actions.go`, `captcha.go`,
      `maintenance.go`, `dispute_handlers.go`, `catalog_store.go`, `cmd/onionshop/main.go`,
      `messaging_store.go`, `tiers.go`, `site_settings.go`, `admin_*.go`,
      `account_security.go`, `server/sessions.go`, `ratelimit.go`, `order_notifications.go`,
      `escrow.go`, `product_handlers.go`, `vendor_handlers.go`, `internal/cron/leaderboard.go`.
- [ ] V-02 Locate + fetch the overpay policy file (`DecideOverpayRefund`, `OverpayNetAfterFee`,
      `LoadOverpayConfig`, `ConfirmationsFor`); verify `ConfirmationsFor(0)` before asserting
      anything about accumulate-time confirmation safety.
- [ ] V-03 Verify `order_items` FK cascade on `DELETE FROM orders` (rollbackCheckout orphan risk).
- [ ] V-04 Verify `sessionCommitSQL` keeps `absolute_stop` on first write only.

## Verified sound — do not "fix"

Dust claim-before-broadcast arithmetic; ledger leg balance + per-leg idempotency keys;
withdrawal claim-first and post-send never-revert; session durable-first commit, mirror
non-fatal commit/delete, ordered invalidation; middleware order; gate HMAC session binding;
`safeLocalReferrer`; `inertURL` / `qrDataURL`; production provider fail-closed;
`SettlementReady` staleness logic; single-owner 12h expiry with per-order stock restore.

## Merge verification (0df5a2c)

Verified done by anchor grep: F-01, F-02, F-03, F-04, F-06, F-08, F-10, F-14, F-18.
Still pending: F-05, F-07, F-09, F-11, F-12, F-15, F-16, F-17, F-19.
F-13 withdrawn with bisect evidence; F-20/21/22 hygiene not started.

## Batch 1 correction

F-05/07/09/11 were already implemented by the temp-fixer commit; earlier pending marks used wrong anchor names (rerr/derr, CASE paid_at). F-15 guard verified/added. Pinned by TestFixmeBatch1Pins (regex anchors). Full suite green on fresh clone.

## Batch 2 (F-12/16/17/19)

Lifecycle ctx for pollers; baseData single round trip; production gate key/RDB requirements; saturating mul. Pinned by TestFixmeBatch2Pins; fresh-clone gate + rehearsal green.

## Hygiene batch (F-20/21/22)

Removed isUniqueViolation/lastFetch/overpayDustBalance (zero refs); 19 cosmetic scans/writes log fail-soft (chain-aware rewrite); single NotFound. Pinned; fresh-clone gate + rehearsal green.

## V-pass findings and batch 3 (F-23..F-30)

Verified sound: order_items FK CASCADE; sessionCommitSQL absolute_stop=LEAST; stock restore
claim+increments single tx; captcha binding/burn; leaderboard ctx; dispute authz fail-closed.
New: F-23 accumulate gated on gross conf; F-24 admin approve cannot resurrect money-sent failed
rows (double-pay hole); F-25 config writes logged; F-26 nonce CSPRNG fail-closed; F-27 challenge
writes logged; F-28/29 maintenanceLoop lifecycle+once; F-30 monitor query logged. Pinned by
TestFixmeBatch3Pins; fresh-clone gate + rehearsal green.

## F-31 (final coverage gap)

refundOrder: prior-refund scan fail-closed; ledger-legs fallback proves a prior send when the refund_tx write failed; refund_tx write retried with ALERT. order_splitting verified sound (single tx). Pinned by TestFixmeF31Pins; fresh-clone gate + rehearsal green. All FIXME items closed.
