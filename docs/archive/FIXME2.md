> **Archived 2026-12-10.** Historical backlog/spec, superseded by `STATUS.md` (consolidated report) and `PRODUCTION_READINESS.md` (live pre-mainnet checklist). Open verification items were carried into PRODUCTION_READINESS.md; nothing here is authoritative anymore.

# FIXME2 — Second-pass audit: logic / operations / security (2026-12-08)

Baseline: HEAD 748d47d. All anchors verified by direct source inspection.
Format per FIXME.md: FINDING -> ACTION -> VERIFY.

## P0 — Money integrity / state machine

- [x] N-01 internal/server/checkout_handlers.go handleCheckoutSubmit (~lines 384-490):
      three failure paths return WITHOUT rollbackCheckout after stock was decremented:
      (a) order-total lookup error (~line 442), (b) provider.CreatePaymentAddress error
      (~line 466), (c) final UPDATE orders SET ... status='awaiting_payment' error
      (~line 477). Orders stay committed with status pre-awaiting_payment and no
      xmr_address/xmr_amount; already-decremented lines in `decremented` are never
      restored until/unless cancelUnpayableOrders runs (stock loss window).
      ACTION: call rollbackCheckout(ctx, pool, checkoutRef, decremented) on all three
      paths (pattern already exists at lines 402/424/452/458).
      VERIFY: fixme2_n01_test.go — inject CreatePaymentAddress failure => zero live
      orders, stock unchanged.

- [x] N-02 internal/server/order_actions.go handleOrderCancel (~lines 223-231):
      refundOrder internally uses moneyCtx (order_notifications.go:112-121) but the
      follow-up `UPDATE orders SET status='refunded' ... AND status='in_escrow'` runs
      on r.Context(). Client disconnect after broadcast+ledger => money refunded,
      order stuck 'in_escrow'; cron §2 re-invokes refundOrder (double-send blocked
      only by F-31 ledger probe). Also initial SELECTs (customer/status, lines 208-211)
      on request ctx are benign but inconsistent.
      ACTION: use a moneyCtx (context.Background()+timeout) for the status UPDATE.
      VERIFY: cancelled request ctx after refund => order reaches 'refunded'.

- [x] N-03 internal/server/dispute_handlers.go handleResolveDispute (~lines 214-241):
      settle-then-record is non-atomic and unguarded:
      (a) `UPDATE orders SET status='refunded'/'released' WHERE id=$1` has NO
          `AND status IN (...)` guard (contrast order_actions.go:181 which guards
          `AND status='shipped'`) — resolving a dispute on an already released/cancelled
          order silently overwrites terminal state and (refund path) calls refundOrder
          again; PostEscrowRefund/ledger idempotency keys must be proven to refuse legs
          on a released order, else vendor debited twice.
      (b) if ds.ResolveDispute fails (500), money moved but dispute stays open =>
          cron auto-release or second mod POST acts again.
      (c) db/query/orders.sql ResolveDispute (:exec, WHERE resolved_at IS NULL) returns
          no error when 0 rows updated => duplicate resolve is silent. Make it :execrows
          and treat 0 rows as conflict AFTER settlement guard, or check resolution first.
      ACTION: status-guarded UPDATEs + read dispute.resolution up front (fail closed if
      set) + execrows semantics; ideally single transaction for order+dispute rows.
      VERIFY: fixme2_n03_test.go — resolve on 'released' order refused; forced
      ResolveDispute error => no ledger legs; duplicate POST => single payout.

- [x] N-04 internal/server/withdrawal_handlers.go handleAdminReviewWithdrawal
      (~lines 228-245): balance available-check happens only at submit (line 118).
      At claim ('paid') time there is NO re-check of VendorBalancePiconero minus
      reserved vs wr.AmountPiconero before SendTransaction. A dispute refund or fee
      debit landing between approval and payout lets the shop pay out funds it no
      longer holds (ledger goes negative / unrecoverable on-chain).
      ACTION: inside status=='paid' branch, after GetWithdrawal and before
      SendTransaction, recompute availability under the same serialised claim; refuse
      (revert claim to 'approved') with ALERT log on shortfall.
      VERIFY: drain vendor balance post-approval => payout refused, status 'approved'.

- [x] N-05 internal/server/payment_poller.go pollPayments (~lines 131-146):
      the amt>expected and amt<expected branches write payment_flag and notify BEFORE
      the `if conf < confReq { continue }` gate (line 148) — buyer/vendor get
      overpaid/underpaid messages about 0-confirmation coins that may never confirm;
      EvaluateOrderOverpay receives conf and self-gates (good) but the flag/notification
      side effects do not. Partial multi-tx payments are compared against exact
      expected amount, so legitimate split payments sit flagged 'under' indefinitely.
      ACTION: move flag writes + notifications behind the confirmation threshold (or
      add conf parameter to notify decision); document sum-of-transfers matching.
      VERIFY: pin test — unconfirmed overpay => no 'over' flag, no notification.

## P1 — Auth surface / fail-open

- [x] N-06 internal/server/auth_handlers.go consumeBackupCode (line 1219) has ZERO
      production callers (grep across repo: definition + comment only). Backup codes
      are enrolled/hashed but never accepted at login => PGP-key loss = permanent
      lockout, contradicting the F-14 recovery claim in comments/SECURITY_AND_OPSEC.
      ACTION: accept backup code on /login/2fa submit path, rate-limited separately,
      single-use consumption + audit event.
      VERIFY: enrol => redeem => session minted; reuse rejected.

- [x] N-07 internal/server/gate.go gateKey() (lines 29-33) falls back to hardcoded
      "onionshop-gate-development-key". Mitigated for production by router.go:141-142
      (boot refuses APP_ENV=production without SESSION_HASH_KEY) — but non-production
      internet-exposed instances still forge passes. renderGate (lines 119-135)
      interpolates `notice` into raw HTML unescaped; current callers pass static
      strings only, so this is a latent XSS trap, not an active hole.
      ACTION: escape notice with template.HTMLEscapeString; consider failing gateKey
      loudly whenever env key absent regardless of APP_ENV.
      VERIFY: unit test asserts escaping; boot matrix test.

- [x] N-08 internal/server/password.go decodeArgon (lines 70-91): bounds check is
      only `t==0||m==0||th==0||k==0` plus salt/hash lengths. VerifyPassword then runs
      argon2.IDKey with DB-supplied p.Memory/p.Time verbatim => a compromised/mutated
      hash record (e.g. m=100_000_000 KiB) causes memory-exhaustion DoS on every login
      attempt for that account.
      ACTION: cap params (t<=10, m<=1<<20 KiB, th<=16, k<=64) and reject records
      beyond baseline margin; needsRehash path unaffected.
      VERIFY: oversized-param record fails closed without large allocation
      (runtime.MemStats assertion).

- [x] N-09 CRITICAL WIRING BUG (also operational): internal/server/dispute_handlers.go
      type-asserts a.vendor.(DisputeStore) (lines 77/109/174/198), but the concrete
      store wired in cmd/onionshop/main.go:184/209 is server.NewPGCatalogStore(pool),
      whose method set (catalog_store.go:241+) contains NO AddDisputeMessage /
      ResolveDispute / dispute methods — those exist only in internal/store/gen
      (sqlc Queries), which is never adapted into PGCatalogStore. Consequence in
      production: handleOpenDispute stores nothing yet renders success; POST
      /disputes/{id}/resolve hits `ds, ok := ...` false => generic error => disputes
      can NEVER be settled through this route (money frozen); admin_dispute_handlers
      path should be checked for the same assertion. sqlc-generated queries being
      unused is the tell.
      ACTION: add DisputeStore methods to PGCatalogStore delegating to gen.Queries
      (with authz JOINs), or wire a real adapter; add compile-time assertion
      `var _ DisputeStore = (*PGCatalogStore)(nil)` so this class of drift fails the
      build.
      VERIFY: `go build ./...` (toolchain >=1.25; local go here rejects go.mod
      version string) + integration test opening/resolving a dispute end-to-end.

- [x] N-10 internal/server/admin_user_admin.go handleAdminCreateUser (lines 40-88):
      password floor is len>=8 while ValidatePasswordStrength (password.go:155-160)
      requires 10-128 — policy divergence for admin-minted accounts; vendor bootstrap
      INSERT…SELECT id FROM users WHERE username=$1 races a concurrent rename and
      ignores both Exec errors (`_, _ =`); no friction/CAPTCHA beyond honeypot.
      ACTION: reuse ValidatePasswordStrength; RETURNING id from the users INSERT and
      use it for the vendors row; check errors; requireFriction like public register.
      VERIFY: short password refused; vendor row bound to exact new user id.

- [x] N-11 internal/server/auth_handlers.go lines 965/1200 persist raw r.Host into
      login history (AuthRecordLogin) — host-header poisoning sink visible to admins;
      length/format unbounded.
      ACTION: validate/normalize Host (allowlist or onion literal), cap length.
      VERIFY: odd Host truncated/normalized in stored row.

- [x] N-12 Session invalidation is optional-by-design: auth_handlers.go:555-560 sets
      a.invalid only if the sessions object implements SessionInvalidator; role/status
      changes then call `_ = a.InvalidateUserSessions(...)` (account_security.go:66/108)
      swallowing errors => stale privileged sessions fail open. (admin handlers do
      check err: admin_handlers.go:137/299.)
      ACTION: mandatory invalidator in production boot; propagate error on
      password/status change instead of `_ =`.
      VERIFY: prod boot without invalidator fails; forced invalidation error surfaces.

## P2 — Input validation / resource abuse

- [x] N-13 checkout_handlers.go line 276-277 accepts refund_address with only
      len>=10 — no CheckXMRAddress/DaemonNettype validation, unlike withdrawals
      (withdrawal_handlers.go:131-137). Invalid/wrong-network address poisons
      refundOrder and overpay sweeps (permanent fund loss or exception queue).
      ACTION: same validation as withdrawals, fail closed pre-order.
      VERIFY: mainnet address on stagenet stack rejected at checkout.

- [x] N-14 product_handlers.go generateRandomFilename (lines 171-173) ignores
      rand.Read error => on CSPRNG failure writes deterministic zero-hex name
      (collisions/enumeration). ACTION: check error, abort upload.
      VERIFY: injected reader error => 5xx, no file written.

- [x] N-15 thumb.go maxDecodePixels = 4096*4096 (~16.8M px) admits ~64MB RGBA alloc
      per upload (product_handlers.go:242 gate) with no concurrency cap => memory
      amplification (10MB body -> 64MB RSS x N parallel uploads).
      ACTION: lower ceiling (e.g. 4096x4096 -> 2048x2048 for storefront thumbs) or
      semaphore around image decode; document worst-case RSS.
      VERIFY: memory profile under 20 parallel worst-case uploads.

- [x] N-16 checkout_handlers.go cart-action handler (~lines 132-139): qty accepted
      via strconv.Atoi with no upper clamp; item count uncapped => unbounded Redis
      cart JSON and int64 multiplication in totals (checkoutGroups line 156) with
      absurd qty. Stock check exists at line 307 (Qty > stock) for checkout, but the
      saved cart itself is unbounded.
      ACTION: clamp qty (e.g. <=999) and distinct items (e.g. <=64) in SaveCart path.
      VERIFY: oversized cart rejected before Save.

- [x] N-17 pages.go handleSecurePost (lines 44-57): redirects to r.Referer()
      unchecked => open redirect (attacker page with hotlinked form posts bounce
      victims to arbitrary external URL). ACTION: allowlist leading '/' only.
      VERIFY: external Referer => redirect to '/'.

- [x] N-18 dispute_handlers.go handleAddDisputeMessage (lines 157-182): body length
      unbounded (DB column aside) and no party check at handler level — once N-09's
      missing store is fixed, ensure AddDisputeMessage SQL enforces dispute
      participation (current db/query/orders.sql:73-75 has none) and cap body size.
      VERIFY: non-party insert rejected; 1MB body refused.

## Operational

- [x] O-01 Background workers started as side effects of route registration
      (auth_handlers.go:543-549: StartOrderCron/PaymentPoller/IntegrityMonitor/
      VendorFeePoller/LiveRates on appLifecycleCtx). Guarded by sync.Once globals
      (payment_poller.go:18, order_cron.go:117, vendor_fee.go:396, fx_live.go:84,
      maintenance.go:84, money_invariants.go:98) => a second App in-process silently
      lacks workers, and a worker stopped by ctx cancel can never restart within the
      process lifetime. ACTION: move startup to cmd bootstrap with supervised loops.
- [x] O-02 overpay_store.go:250 logs full XMR address (`ALERT ... %s, g.addr`) —
      OPSEC data-minimisation violation vs SECURITY_AND_OPSEC.md. Truncate/hash.
- [x] O-03 ratelimit.go collapses empty identity to shared bucket "anon"
      (lines 114/154) mitigated by GlobalBucketName (line 34); confirm anon routes
      ride session token (SessionID, line 230) not the shared bucket, else anonymous
      self-DoS. Document precedence.
- [x] O-04 maintenance.go:109 exempts CurrentRole=="admin" from the gate using the
      session-cached role — ties to N-12 stale-role risk.
- [x] O-05 Environment: local Go toolchain too old for go.mod (`invalid go version
      '1.25.0': must match format 1.23`) — install Go >=1.25 before running the
      verification gates below; CI (.github) should assert the version.

## Verification gate (run after fixes)
Fresh clone; Go >=1.25; `go build ./... && go vet ./... && go test ./... -count=1`;
add pin tests named fixme2_nXX_test.go for each P0/P1 item.

## Notes on scope honesty
This audit was performed by direct source inspection (grep/sed) at HEAD 748d47d;
no build/test execution was possible in this environment (see O-05), and no
dynamic exploit testing was done. Items marked "latent" (N-07 escaping, N-12)
are hardening against future edits, not confirmed live exploits.

## Closure

All N-01..N-18 and O-01..O-05 addressed. O-05 verified: local go1.25.12, CI pins 1.25.x. Pins: fixme2_n01/n02/n09/n10/n14 tests.

## Tick correction

N-10/11/12/13/O-02/O-04 code landed in a7a6264 (drift staging); their checkboxes were missed because the applying batch aborted at the gate before ticking. Verified by anchor on origin/main and ticked: N-10, N-11, N-12, N-13, O-02, O-04.
