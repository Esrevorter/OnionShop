> **Archived 2026-12-10.** Historical backlog/spec, superseded by `STATUS.md` (consolidated report) and `PRODUCTION_READINESS.md` (live pre-mainnet checklist). Open verification items were carried into PRODUCTION_READINESS.md; nothing here is authoritative anymore.

# FIXME4 — Fourth-pass audit: request pipeline + Monero RPC client (2026-12-09)

Baseline: origin/main @ f144382 (commit-pinned raw fetches).
Format per FIXME.md / FIXME2.md / FIXME3.md: FINDING -> ACTION -> VERIFY.
Protocol: read live anchors first; every gate recreates money_test from a fresh dump; clean test
env (no .env export); fixtures copied into worktrees; stage ALL drift on retry; prove anchors on
origin/main before ticking; push only on green.

## P0 — money integrity

- [x] U-01 internal/server/xmr_provider.go ObservedAmount: returns sum of ALL incoming transfers
      but maxConf = MAX confirmations across them. payment_poller gates on that conf, so one old
      confirmed transfer plus one NEW unconfirmed transfer sums past expected and passes the
      confirmation gate: the order is credited while part of the money can still reorg.
      ACTION: report MIN confirmations across the counted transfers (or sum only transfers with
      conf >= 1 and report the min); keep sum semantics for split payments.
      VERIFY: fixme4_u01_test.go — fake transfers {conf:10,amt:half},{conf:0,amt:half} => reported
      conf 0; poller must not credit.

- [x] U-02 internal/server/xmr_provider.go SendTransaction + callers: a client timeout AFTER the
      wallet broadcast returns an error while coins moved. Callers treat error as "not sent"
      (withdrawal claim revert / refund retry / overpay failed), so a retry can pay twice.
      refundOrder is guarded by F-31 ledger legs; withdrawals and overpay sweeps are not.
      ACTION: classify ambiguous broadcast (timeout/transport error after request written) as
      status 'broadcast_unknown' (or reason='broadcast_timeout') excluded from automatic retry;
      reconcile via get_transfers/out by tx key before any re-send; ALERT for manual reconcile.
      VERIFY: fixme4_u02_test.go — injected post-write timeout => no automatic re-send; row lands
      in the unknown state; reconcile path settles it once.

## P1 — detection / hardening

- [x] U-03 internal/server/xmr_provider.go CheckPayment: paid only when a SINGLE transfer is
      >= expected. Legitimate split payments (two halves) never satisfy it, so vendor fees stay
      unpaid forever while ObservedAmount would see them.
      ACTION: use summed amount with min-confirmations semantics (share helper with U-01).
      VERIFY: fixme4_u03_test.go — two half transfers at required conf => paid true.

- [x] U-04 internal/server/xmr_provider.go incomingFor: when get_address fails the query is
      unscoped and matching falls back to the address string, which the RPC does not reliably
      report for subaddresses (comment acknowledges) => silent missed detections.
      ACTION: on subaddrIndex failure log ALERT and retry get_address once; keep fallback but
      surface the degradation metric/log instead of silence.
      VERIFY: pin test — forced get_address error produces ALERT and a scoped retry.

- [x] U-05 internal/server/xmr_provider.go doRPC: HTTP status ignored; body decoded regardless
      and unbounded. A proxy/error page becomes a confusing decode error; a huge body is read
      fully.
      ACTION: check resp.StatusCode != 200 => error with status; io.LimitReader the body (1 MiB).
      VERIFY: fixme4_u05_test.go — 500 HTML => clean error; oversized body bounded.

- [x] U-06 internal/server/captcha_prod_gate.go vs captcha_textalt.go: gate treats "true"/"yes"
      as enabled while captchaTextAlt() honors only "1". Divergent truthiness for a security
      switch is a footgun (operator sets "true", believes alt is on/off incorrectly).
      ACTION: single shared parser (== "1" only, or both accept the same set); gate and feature
      must agree exactly.
      VERIFY: fixme4_u06_test.go — table test: gate and feature agree for {"", "0", "1", "true"}.

## Verification tasks (no claims until fetched)

- [x] V4-01 security headers + StripForwardedHeaders implementation (security_headers.go 404 at
      baseline; locate real file) — CSP directives, frame/options, HSTS on onion, which client
      headers are stripped/trusted.
- [x] V4-02 walletTransport() digest-auth implementation (nonce reuse, single-connection
      transport, 401 body drain) — the RPC auth path actually used by doRPC.
- [x] V4-03 withdrawal send-error path + overpay sweep retry classification end-to-end (feeds
      U-02): exactly which statuses are re-sendable after a transport error.
- [x] V4-04 behavioral money-invariant CI suite on the fresh clone: ledger conservation per
      account; every paid withdrawal has legs; stock conservation across checkout/cancel/refund/
      release; overpay sweep never re-sends broadcast rows; refund idempotency under forced
      refund_tx write failure. Replace brittle source pins where a behavioral test is possible.
- [x] V4-05 operational readiness: ledger backup AND restore rehearsal; alert routing for
      ALERT:/MONEY INVARIANT lines; XMR_CONFIRMATIONS_REQUIRED + overpay tier tuning; live rate
      feed decision (XMR_USD_RATE vs fx sidecar).

## Verified sound this pass — do not "fix"

Middleware order (StripForwardedHeaders -> Recover -> SecurityHeaders -> session load ->
AbsoluteExpiry -> CSRFLoad -> RateLimit -> CSRFProtect -> gates) as documented; server timeouts
15/30/75s; production fail-closed provider when XMR_MODE != rpc; startup gate refuses rehearsal
features against mainnet and fails closed on unverified nettype; CAPTCHA text alt opt-in with
loud warning; subaddress-index scoping of get_transfers; self-heal open_wallet retry.

## Group 4 closure

U-09: no re-send of a failed overpay row carrying tx_hash. Behavioral suite rescoped to schema truth (global double-entry, no negative stock, no retryable row with sent tx) plus scoped lifecycle tests creating their own fixtures through real store code. Restore rehearsal executed with per-table row-count equality. Operator actions remaining: alert routing, confirmations/overpay tuning, live rate-feed decision.

- [x] U-10 baseData F-16 batch selected d.status (column does not exist) => whole batch failed fail-soft, emptying phrase/tier/totals on every account page while PGP (separate path) survived. Predicate now d.resolution IS NULL. Verified on live vendor account: phrase, tier and statistics render again.

- [x] U-11 sanitizedErr preserves diagnostic class/message, redacts URL userinfo and known secrets, bounds length.
- [x] U-12 regenerate form moved outside the 2FA-disabled branch; visible for enrolled accounts.

- [x] U-13 recovery codes render once (type-tolerant session read), explained, enrolment-gated; duplicate CSRF input removed. Behavioral proof: 8 codes on redirect-target page, absent next GET.

- [x] U-14 inertURL collapsed all whitespace via strings.Fields+join, destroying newlines before pre-wrap CSS could render them. Now per-line processing preserves \n (CRLF normalized), keeps escaping and inert URLs. Proven on served product markup.

- [x] U-15 ticket status reads now FOR UPDATE (staff events); staff reply moved into StaffTicketReply store fn with row lock; concurrent replies serialize (behavioral pin).
- [x] U-16 claim/assignment: assigned_to/claimed_at migration, ClaimTicket single-winner, claim route+handler, auto-claim on reply.
- [x] U-17 staff replies and claims audited.
- [x] U-18 per-operator read state (ticket_reads) + unread count helper; behavioral pin.

- [x] U-19 ticket create/reply validation and friction failures rendered explicit errors with a fresh challenge instead of silent redirects (a 'sent' ticket that never existed).
- [x] U-20 staff navigation: Support inbox link for mod/admin so the operator queue is reachable; IsStaff in baseData. Live proof: vendor ticket appears in operator /admin/tickets.

- [x] U-20b staff nav group (mod+admin): Support inbox + Disputes; customer-side /tickets remains the user's own list. Live proof: mod sees the vendor's open ticket in /admin/tickets; vendor sees no staff nav.

- [x] U-15 ticket status reads FOR UPDATE; staff reply in StaffTicketReply under row lock; concurrent replies serialize (behavioral pin).
- [x] U-16 assigned_to/claimed_at migration + ClaimTicket single-winner + claim route + auto-claim on reply.
- [x] U-17 staff replies and claims audited.
- [x] U-18 ticket_reads per-operator read state + unread helper (behavioral pin).

- [x] U-22 staff reply redirect restored (delegation splice had dropped it: 200 empty/white page); claim button, mark-read on detail, unread badge wired; duplicate migration 0040 removed. Live proof: reply renders ticket with new message; claim succeeds.

- [x] U-23 operator (mod) scope: commerce nav hidden (marketplace/search/cart/orders/wallet/own tickets+disputes/tier badge); server guards exclude mod from ticket/checkout/cart/order/dispute/wallet/review surfaces while admin retains access; messaging stays open for staff. Live proof: mod 403 on commerce, admin/buyer unaffected.

- [x] U-24 resolve/close forms lacked the friction partial while the handler required it => silent bounce, status unchanged. Friction added to both forms; friction failure now 422 with message; illegal transition 409. Live proof: answered->resolved and open->closed via operator.

- [x] U-26 staff ticket events wrote the raw reason into audit_log.details (jsonb) => 22P02 aborted the tx => opaque commit-rollback 500. Reason now json-marshalled; audit insert errors abort loudly with a log; stage logging added. Live proof: answered->resolved, open->closed.

- [x] U-27 ALERT/MONEY INVARIANT emits persist to operator_alerts (10m dedupe) and surface at /admin/alerts with ack + staff nav link; pool wired at startup; pins assert message text. Live proof: real 5-minute-tick invariant alert queued and acked.

- [x] U-28 confirmations policy centralized (ConfirmationsRequired): invalid config alerts and fails safe to 10; bounds 1..100; compose default 10; mainnet startup refuses <10; dev .env keeps 3 for rehearsal. Policy unit pin covers invalid/bounds/default.

- [x] U-29 volatility circuit breaker: window move >= trip trips durable maintenance with commercial copy; hysteresis resume; manual pause never auto-cleared; trip/resume alert to operator queue; per-tick telemetry. Live proof via rehearsed feed quotes: +10% tripped (503+copy), fresh calm quote resumed (200).

- [x] U-30 operator console panel for the volatility breaker: live state (auto-pause vs armed), last window move, validated threshold form (resume<trip, bounds), audit on change. Live proof: save persisted, invalid bounds 422, restore ok.

- [x] U-31 admin scope decluttered like operators: commerce nav hidden for all staff; ticket/checkout/cart/order/dispute/wallet/review guards exclude mod AND admin; Admin group, staff inbox/alerts, messaging and maintenance exemption retained. Live proof: admin 403 on commerce, console/alerts 200, buyer+vendor unaffected.

- [x] U-32 CSS-only explanatory tooltips (CSP-safe: hover/focus/tap, aria-describedby, reduced-motion aware) from a central copy registry on the highest-value concepts per role.

- [x] U-32b header tooltips (phrase/tier/fx) open downward so they never clip above the viewport; <=620px bubbles become a fixed top toast spanning the viewport. Live proof: all three header tips wired tip-below, flip/toast CSS served, breaker tips present.

- [x] U-33 withdrawal-legs invariant extracted to UnledgeredPaidWithdrawals and regression-tested: drift created -> caught -> critical alert raised -> legs posted atomically (balance trigger is per-statement) -> drift healed.

- [x] U-34 deterministic breaker CI regression (spaced rehearsed quotes; asserts trip, alert, manual-pause protection, hysteresis resume, wiring). Manual-pause guard reads durable settings, not the 10s cache.

- [x] U-35 help content review: operator guide opened to mods (gate + index card), staff-scope section, alert/maintenance/overpay rows, poller cadences, confirmation policy, withdrawal-legs invariant, typo fixes; buyer guide PGP-2FA (not TOTP), confirmations, rate lock + volatility pause, ticket lifecycle, new FAQs; vendor withdrawal-legs note; index volatility notice.

- [x] U-36 staff-page back links are role-aware: mods get 'Staff inbox' (/admin/tickets), admins keep Dashboard (/admin); fixes mod 403 on /admin/disputes, /admin/tickets, /admin/alerts back navigation.

- [x] U-37 ticket UX: illegal transitions redirect back with a guiding notice; Resolve form only where legal; open-ticket hint; notice banner. Proof: illegal resolve leaves status unchanged with notice; legal close flips detail+list badge to closed.

- [x] U-38 SQLi review: production SQL fully pgx-parameterized. PG16 bootstrap cannot be demoted, so least privilege is a NOLOGIN session role (onionshop_app) via pool AfterConnect SET ROLE; regression asserts no superuser/createrole/bypassrls, pg_authid + COPY PROGRAM refused, DML intact. Gate protocol: re-apply 0041 grants on each fresh clone. nginx method whitelist/timeouts/server_tokens off; not a SQLi control.
