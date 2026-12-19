
## Testnet rehearsal (clean rewrite, payer-verified)

| escrow wallet | OK | 9vAT5QTxbQ3dW8dz... |
| payer wallet | OK | A2oRoKDoW37687Fg... |
| payer funded | OK | unlocked=1318000000000 |
| buyer login | OK | ok |
| product | OK | /product/58bdbc86-aaf9-4ace-86f0-17e571f44989 |
| checkout | OK | 200 |
| pay page | OK | 200 |
| invoice | OK | 733333000000 piconero -> BcWYenmEEMCVjkZ3... |
| mining active | OK | height=111800 |
| payer broadcast | OK | c0627706ff4e4540 |
| payer records spend | OK | THIS is the assertion that catches misrouting |
| payer conf>=4 | OK | conf=160 |
| poller -> in_escrow | OK | status=in_escrow |
| vendor login | OK | ok |
| shipped | OK |  |
| released | OK |  |
| vendor ledger credited | OK | 2933332000000 piconero |
| withdrawal requested | **FAIL** |  |

## Ratings (7-day) + tiers, docs reconciled
Static class tokens (contract strips actions) with data-level styling; store/handler/copy window 7d; tiers computed from released orders; README/PRODUCTION_READINESS/AUDIT/TASKS reconciled (balance_sat wording, health endpoint note, tier docs).
Skips: 

## Marketplace cards show vendor reputation
StorefrontProduct carries rating/count/stars/tier; DecorateProducts fills them with a per-vendor cache (one query pair per shop per page). Card line inserted after the shop link in home/search/category/shop grids. Skips: page_search.html (no /u/ anchor), page_vendor_products.html (no /u/ anchor)

## Anonymous homepage 500 fixed + execution guard
The card-rep snippet was inserted into page_catalog_home.html's TopVendors range (TopVendorRow lacks reputation fields), so "/" 500'd for everyone including logged-out visitors; the real grid (partial_products.html) was already correct. Removed the misplaced span and added TestCatalogTemplatesExecuteWithReputation, which EXECUTES catalog_home/search/category/shop with populated slices — parse-only tests cannot catch wrong-struct field references. Anonymous smoke checks (/, /search, /help, /login, /register, /static) added to the verification step.

## Duplicated page copy removed
The messages intro was rendered twice (page paragraph repeating copy already supplied by the layout/handler). Removed the duplicate, swept every template for adjacent identical paragraphs and layout-owned copy, and added TestNoDuplicatedIntroCopy so the class fails at test time rather than in the browser. Verified live: /messages intro appears exactly once; messages/orders/disputes/tickets/account/wallet render 200 with no duplicated paragraphs; anonymous /, /help, /login, /register still 200.

## Per-user clear actions (inbox / completed orders / resolved disputes)
Migration 0025 adds viewer-scoped order_hides/dispute_hides; list queries scoped so terminal orders and resolved disputes can be hidden per user while active orders, open disputes, ledger rows, counterparty copies and mod evidence are untouched. Messages clear reuses the existing per-thread hide semantics. UI uses confirmation-gated forms (no JS). Hides reduce on-site footprint per user; true purge remains a retention-policy decision.
Skips: orders list WHERE anchors, messages hide/list store signatures

## Clear actions completed
Orders list queries scoped tolerantly; dispute filter re-targeted to user-scoped lists (admin injection reverted); messages bulk-hide reuses the single-hide SQL. Verified buyer+admin orders/disputes/messages/admin-disputes all 200; ledger untouched.
Skips: 

## Ratings made reachable
The review backend existed but no template linked to /account/reviews, so buyers could not rate vendors. Entry points added on released order detail, the orders list and the account page; reviewable window confirmed/normalised to released_at + 7 days. Live verification: reviewable forms=see log, submission=True.
Skips: 

## Written reviews surfaced on shop and listing pages
New read model PublicReview + queries over reviews -> order_items -> orders, restricted to released orders and non-empty bodies: /u/{handle} shows up to 20 shop reviews, /product/{id} up to 10 for that listing plus the shop's aggregate. Reviewer identity is never rendered (anonymous-marketplace correlation risk); bodies are escaped by html/template. Execution guard extended to the product page; both pages verified anonymously.
Skips: 

## Money-before-state pass (step 1)
Withdrawal payout now claims the state transition first (serialised, terminal-guarded) so duplicate POSTs cannot double-pay; the claim is reverted only when nothing was broadcast. Admin force-cancel refunds escrowed funds instead of stranding them. Buyer cancel refunds before flipping state. Dispute resolution settles money (vendor credit / buyer refund) before recording the decision — notifyOrderEvent only writes messages and never credited anyone. refundOrder no longer ledgers or announces a refund when the broadcast failed, and never re-broadcasts an existing refund_tx. /disputes/{id} renders the real template with reason, evidence, reply form and moderator decision.

## Semantics pass (step 2)
Order cron now settles money before state: auto-refund only flips to refunded after a successful broadcast+ledger, auto-release credits the vendor before flipping (errors logged and retried next pass). Migration 0026 adds orders.stock_restored; restoreOrderStock claims the flag and increments stock in one transaction, called on refund and on payment-timeout cancellation, fixing the inventory leak from expired orders. Reviews are gated on released orders only and the 7-day window is measured from released_at rather than updated_at.

## Money suite green (step 3)
Fixture cloner now mints fresh values for every UNIQUE column (discovered from pg_index) and lets order_items.id default, so cloned orders no longer collide on orders_xmr_payment_id_key. Suite passes in-network against a disposable clone: release/refund idempotency, payout leg replay, unbalanced rejection, append-only enforcement, over-balance and terminal-withdrawal refusal, stock-restore-once.

## Un-shabby pass (step 4)
FX: XMR_USD_RATE operator override + honest rate-source note site-wide and locked on the pay page; mainnet gate + egress posture documented (live feed NOT added — isolation preserved). Rate limits: authenticated reads of /messages//tickets/ ride the default bucket, writes stay tight. Tidy: VendorRating and pay-page probes collapsed to the verified schema, 12h window named, redundant 0024 index dropped (0027), unreferenced handleWallet removed, 35 untracked one-off scripts deleted.
Skips: 

## Live FX via Tor sidecar + 180-day retention (step 5)

The egress blocker was `internal: true` (no gateway/DNS), not Tor. Added
`cmd/onionshop-fx`, a minimal sidecar on `edge_net` + a Redis-only `fx_net`;
on Whonix its traffic is torified by the Gateway. It publishes XMR/USD and
fiat cross-rates to Redis (2h TTL); the app reads them, labels the age, and
still honours `XMR_USD_RATE` as an explicit override. The doomed in-app HTTP
refresh was removed. Fiat defaults corrected to USD→EUR 0.92 / USD→AUD 1.52
(they previously inverted the convention). Retention purges aged terminal-order
plaintext, aged non-disputed messages and login_history at 180 days, never
ledger/dispute/live-order data. Probe: ok; app shows live rate: True.
Qwen.md is ground-truth alignment, not a changelog — left untouched.
Skips: 

## Rate safety + honest lock label + CAPTCHA default (step 6)

Live feed confirmed through the Whonix Gateway (XMR/USD 386.63). Production
checkout now fails closed without an operator rate or a <2h feed quote, so a
restart can never price at the $150 built-in default. The pay page previously
printed the LIVE rate under "Invoice locked at"; it now derives the rate from
the order's own stored USD/piconero amounts. captchaTextAlt flipped to opt-in
(== "1"); dev compose sets it explicitly for the spider, production must not.
Unit tests pin fail-closed behaviour, override precedence and locked-rate math.
Skips: internal/server/captcha_textalt.go:captchaTextAlt

## Image digest pinning

Resolved local-first (pin what we build and test with), registry API as fallback.

| Image | Digest |
|---|---|
| `nginx:1.27-alpine` | `sha256:65645c7bb6a0661892a8b03b89d0743208a18dd2f3f17a54ef4b76fb8e2f2a10` |
| `postgres:16-alpine` | `sha256:f377d590e5474681d4d7838635031a2b50647923b7abfa803ce9b5ff35d5c663` |
| `redis:7-alpine` | `sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe` |
| `golang:1.25-alpine` | `sha256:1ae0735f00daffa3aaf1363a5184c0d2dc55c78e3db4ec70241cdac97bf84b59` |
| `alpine:3.19` | `sha256:6baf43584bcb78f2e5847d1de515f23499913ac9f12bdf834811a3145eb11ca1` |
| `ghcr.io/sethforprivacy/simple-monero-wallet-rpc:v0.18.3.4` | `sha256:b139e87dafffbba91ff60a9dd56fe03279a37d6af5352a668cfe37d718304b97` |

Pinned in `docker-compose.yml` (nginx/postgres/redis and the wallet default),
`.env` (`WALLET_RPC_IMAGE`, untracked), and both `Dockerfile` FROM lines. The
sqlc tarball is now checksum-verified inside the build (f56954667ca54dce79a9246aa8b01b734f5deb6d2064f630f98cebe4fb4b8933). `monerod` was already
pinned; `app`/`fx-feed`/`backup` are local builds. `.env` and `CRED` are
explicitly gitignored.

Digest pinning freezes updates: re-resolve, read the upstream changelog, rebuild,
gate, and commit deliberately. Running postgres/redis/nginx containers were not
recreated — pull and roll them at a maintenance window.
Unresolved: none

## CAPTCHA accessibility: declined by decision

No text/logic/audio CAPTCHA alternative will be implemented — every
machine-readable challenge is bot-solvable and would replace a real boundary
with a cosmetic one. Recorded as an ADR in docs/DECISIONS.md; the stale "open
accessibility item" wording in PRODUCTION_READINESS.md is retired and
SECURITY_AND_OPSEC.md states the boundary explicitly. `captchaTextAlt` stays
opt-in and now logs a one-shot warning when enabled, so the dev-only escape
hatch is visible in `docker compose logs app`. Unit test pins opt-in behaviour.
Accepted limitation: screen-reader users cannot complete the challenge.

## README rewritten with diagrams

README.md now documents the whole solution for a security-literate audience:
threat model, logical and network SVG diagrams (docs/diagrams/), service
inventory, middleware order, the full money path with its invariants, auth and
anti-abuse posture, reputation, retention, configuration, operations, supply
chain, testing (including the money suite and settlement rehearsal) and the
accepted-risk list. Any Quickstart section from the previous README is
preserved as an appendix. Diagrams are validated as well-formed XML and all
relative links resolve.

## Incident: broken refactor published by carry-forward

An aborted run left a half-applied inertURL extraction (doubled comma) in
auth_handlers.go. The next script's carry-forward (`git add -u` + commit + push)
published it, so origin/main stopped building; later runs skipped the pin block
because the helper already existed, and the revert never touched the file
because those runs had not modified it. Repaired by restoring the file from the
newest commit in which it parses, verified with build + full tests, pushed.
Carry-forward is now gated on `gofmt -e` and discards local edits instead of
publishing an unparseable tree.

## Edge hardening + XSS/SQLi/IDOR audit

nginx: /uploads/ now restates every security header (a location with its own
add_header inherits none) and uses a strict upload CSP — default-src 'none',
script-src 'none', object-src 'none', frame-ancestors 'none', base-uri 'none' —
plus X-Frame-Options and Permissions-Policy that were previously dropped.
Added a GET/HEAD/POST allowlist, dotfile deny, and raised the body cap to 12M to
match the app's newly enforced 10 MiB aggregate image budget (per-file caps
alone allowed 5x10 MiB past a 10M edge limit, surfacing as raw nginx 413s).

Audit: no template.HTML/JS/URL constructors anywhere in non-test code; all SQL
uses pgx placeholders except retention.go's column loop, which iterates a
hardcoded literal slice (reviewed-safe). No WAF was added: generic rulesets
false-positive on PGP keys, encrypted blobs and Monero addresses.

Verification: header presence asserted live on /, /static/, /uploads/ and
/health; TRACE rejected; vet/idor_matrix.py provisions a second buyer and
asserts differentially that it cannot read the first buyer's orders, disputes
or tickets (content-based, since the app styles its 403/404 and redirects
anonymous users, making status-only checks unreliable).

## Maintenance in the Admin dropdown

The Admin menu now carries a Maintenance entry beside Settings/Vendors/
Withdrawals, cloned from a sibling anchor so it inherits the exact dropdown
classes. A status dot rides a data attribute (static class token, CSS-contract
safe): steady green when the site is live, amber pulse when paused, with a
screen-reader label and a tooltip stating the current state. AuthData gained
MaintenanceOn, populated from the in-memory flag cache so the indicator costs no
query. Tests pin that the dot follows the real flag, that exactly one entry
exists, and that .nav-dot is defined. Verified live against the database flag.
Skips: 

## Pay page: outstanding figure fits its card

The XMR figure rendered far larger than the summary column, overflowing the
OUTSTANDING card. The figure, countdown and order id now carry dedicated classes
injected onto the real elements in page_pay.html, styled last in shop.css:
amount capped at 1.3rem with tabular figures and no digit breaking, countdown no
longer wraps, order id reduced so it stops consuming four lines. Money is never
truncated. Verified live: stylesheet served with the rules and the rendered pay
page carries the class. Skips: outstanding figure (already tagged), countdown (already tagged), order id (already tagged), css already present

## Operational fixes (wallet auto-open, monerod probe, site_flags consolidation)

Both monero-wallet-rpc and payer-wallet now pass `--wallet-file` (escrow/payer)
so they auto-open on container recreate rather than serving a JSON-RPC endpoint
with no wallet loaded — the root cause of "No wallet file" after up -d.

monerod healthcheck rewritten: the bash+`/dev/tcp` probe could never pass on the
image (no bash), masking real outages behind a permanent-red status. Now uses
`wget` against `/getheight` and asserts `"status":"OK"`, which checks the RPC
layer, not merely that a socket is bound.

Migration 0029 consolidates site_flags (introduced 0028 for maintenance mode)
into the pre-existing site_settings table, copying rows and dropping the
duplicated table. maintenance.go reads/writes site_settings now; sweeped for
leftover references. A single key/value table is easier to audit and back up.

Verified live: payer-wallet returns its address, escrow wallet returns balance,
monerod health status green, maintenance flag readable from site_settings,
site_flags gone.
Skips: monero-wallet-rpc wallet-dir anchor, payer-wallet wallet-dir anchor

## Branch cleanup

Audited every remote branch against origin/main (default branch read from the
GitHub API, not assumed). Deleted only branches fully merged into it with no
open PR: find-security-vulnerabilities-3492a, fix-go-build-errors-5f55d, fix-open-audit-points-313ad, fix/currency-orange-highlight, fix/fixmefirst-actions, fix/sqlc-build, github-onion-shop-continuation-307e7, go-image-scrubbing-and-catalog-tasks-3c8bf, qwen-code-900feda5-d20c-4130-8f35-f752151307e7, qwen-code-9e2a012c-b9a9-4d88-8425-f5a0d0929430, qwen-phase4-product-crud, qwen-security-fixes, shopping-platform-interface-optimization-29430. Pruned local branches that were merged or whose upstream is gone:
shopping-platform-interface-optimization-29430. Unmerged branches were left untouched for review: none. Branches with open
PRs were protected: none.


## Action-row consistency across all templates

Audited every web/templates/*.html for action rows (class matching actions /
toolbar / btn-group) that mix a styled button with bare anchors, and normalised
those anchors to the existing .btn-secondary class. The pay page's "Back to order" and
"Message vendor" now match "Refresh status". Prose, nav, footer, chip and badge
links are excluded by rule so inline links stay inline. Ground truth (container
tag + bare-anchor labels) printed for every row before editing; app image
rebuilt because templates are COPY'd into the runtime image, not bind-mounted.
Rows normalised: 3 across 2 file(s).


## .btn-secondary had no box model (site-wide button inconsistency)

The class received only colour declarations and was absent from the base
`button,.button,input[type=submit]` selector, so any standalone
<a class="btn-secondary"> rendered as a plain link — the pay page's "Back to
order" and "Message vendor" beside the properly boxed "Refresh status". Templates
were already correct; the stylesheet was incomplete, which is why a template-only
audit found nothing. Fixed in CSS once, for every page using the class, with
hover/active/focus states and narrow-screen width parity.

Payment note: the raw RPC entry proves address equality holds, so the earlier
subaddr_index hypothesis was NOT the cause; incomingFor remains as a hardening
improvement. pollPayments has been dumped in full for the next fix.


## Poller observability (why the payment path was undiagnosable)

pollPayments silently `continue`d when ObservedAmount reported not-found, and on
the success path it never wrote observed_piconero — so "observed=0" carried no
information and every diagnosis based on it was unfounded. It now logs
found/amt/expected/conf per order and records observed_piconero on success.
Exact-amount equality is required, while the UI shows only 6 decimals, so a
stored amount with sub-micro-XMR precision would read as an underpayment; the
log now makes that distinction visible.


## ROOT CAUSE of all stalled payments: one NULL address aborted the whole scan

pollPayments scanned xmr_address into *string. Order 14125212 (created by a
failed checkout attempt) had xmr_address NULL and amount 0. pgx ABORTS the entire
row iteration on a scan error, and with no ORDER BY that row came first, so every
payable order was discarded: "poll selected 0 payable orders" while the wallet
held a confirmed 111-confirmation payment. A single malformed row stalled
payment detection site-wide.

Fixed: scan into pgtype.Text and continue on bad rows; exclude NULL/zero rows in
SQL; self-heal unpayable awaiting orders after 5 minutes; rows.Err() checked and
per-order decisions logged. Pinned by TestPayableRejectsUnpayableRows.

Verified: the pre-existing paid order 00c52ba1 transitioned to in_escrow with
observed_piconero recorded, with no new payment.


## Checkout: failed CAPTCHA kept its shipping options

fail() in handleCheckoutSubmit set Error/Cart/TotalSat/Captcha but never
VendorGroups, so the re-render had a nil group slice and {{range .VendorGroups}}
emitted neither the radios nor the "no options" fallback. The checkout GET's
group-building block is now a shared helper (checkoutGroups) used by both paths.
Extraction is scoped to handleCheckoutGet — handleCartGet has an identical
prologue and was corrupted by an earlier first-match attempt. Pinned by a
regression test on fail()'s body; verified live with a deliberately wrong CAPTCHA
and a check that /cart still renders.


## PGP: crypto proven by round-trip; two competing key stores found

encryptToVendor's crypto is now split into encryptToKey and PROVEN by a test that
encrypts with the production helper and decrypts with the matching private key,
and asserts an unrelated key cannot. Previously "produces an armored blob" was the
only evidence, which was never sufficient.

RETRACTION: an earlier entry claimed two competing key stores. That was wrong —
vendors.pgp_public_key does not exist. The audit query errored, parsed zero keys,
and reported a mismatch against an empty set. There is ONE store,
users.pgp_public_key, and encryptToVendor reads it correctly by the vendor's user
id. The crypto is proven by TestEncryptToKeyRoundTrips (encrypt with the production
helper, decrypt with the matching private key, unrelated key refused).


## Rehearsal order d598666c paid and escrowed

Paid exactly from the DB amount after topping up the payer (a -17 despite
sufficient reported unlocked balance was locked change). Confirmations mined to
the unwatched buyer address. Delivery ciphertext recipient compared against the
vendor account key and exported for local decryption.


## PGP verdict: implementation valid; the machine had no secret keys

GnuPG 2.4.7 independently parsed the delivery ciphertext, identified the ECDH
recipient 5C92AF99345B2F93 (the encryption subkey of the vendor's stored key), and
read PKESK + SEIP v1 with MDC — the standard interoperable format, no AEAD. The
decryption failure was "No secret key": ~/.gnupg was created by that very command,
so the keyring was empty. The private counterpart of
CCC5CD1D583BA4907F54EBE65C92AF99345B2F93 has never existed on this host.

Two corrections to earlier claims: the "two competing key stores" finding was a
false positive from a query against a non-existent column, and "the crypto is
proven" was overstated while the only evidence was a same-library round-trip.
Interoperability is now pinned by TestEncryptToKeyEmitsGnuPGCompatiblePackets,
which asserts PKESK + SEIP v1 and the encryption-subkey recipient on the wire.


## Rehearsal 2839c85b paid, escrowed, ciphertext exported

Paid exactly from the DB amount; confirmations mined to the unwatched buyer
address; poller moved it to in_escrow. Delivery ciphertext recipient compared
against the vendor's current stored key and exported to ~ for local GnuPG
decryption.


## Platform commission (1%) and vendor fee (600 USD), both admin-configurable

Migration 0030 adds orders.platform_fee_bps (default 0, so existing orders are
grandfathered), a platform_fee account, and sets platform_fee_bps=100 and
vendor_fee_usd_cents=60000. The rate is LOCKED on each order at checkout, so an
admin change never alters in-flight terms. PostEscrowRelease now posts three
balanced legs when a fee applies (escrow debit total, vendor credit net,
platform_fee credit fee) with per-leg idempotency keys; refunds are untouched.
platformFee floors and splits the division to avoid int64 overflow, pinned by
TestPlatformFeeArithmetic including the net+fee==total identity.

/admin/settings exposes both values; the commission field is in hundredths of a
percent (basis points), capped at 20%.

pollVendorFees had the SAME NULL-scan abort that stalled order payments: it now
scans nullably, filters unpayable rows in SQL, checks rows.Err() and logs each
cycle.


## PGP card: one form, one challenge

The account page rendered the SAME challenge five times (five friction includes
all drawing .Captcha), and the PGP card split upload and clear into two forms with
the textarea prefilled with the stored armored key. No verification bug — one
purpose, one slot — but it read as several unrelated tasks.

The card is now a single form: fingerprint prominent, stored key behind a
disclosure, an empty paste field, and Save/Replace plus Remove as a second submit
button using formaction. One verification covers both actions. Pinned by
TestPGPCardIsSingleFormSingleChallenge.


## TOTP parameters: SHA1, 6 digits, 30s — pinned and stated

Implementation is github.com/pquerna/otp v1.5.0. Generate was called with only
Issuer and AccountName, inheriting library defaults (SHA1/6/30). Those are now
explicit in GenerateOpts, and the setup page states them for users who type the
secret instead of scanning the QR, including the +/-1 step skew tolerance.
TestTOTPParametersMatchWhatThePageStates asserts the otpauth URL carries
algorithm=SHA1, digits=6, period=30 and that a fresh code validates, so the page's
promise cannot drift from the code.


## 2FA setup: secret no longer silently regenerated; QR restored on failure

handle2FASetup minted a NEW secret on every GET and overwrote pending_totp_secret.
handle2FAEnable's fail() left TOTPQRCode empty, so the template displayed "QR code
could not be generated — restart setup" on any failed attempt. Following that
advice regenerated the secret while the authenticator kept the old one, producing
an unrecoverable "invalid authentication code" loop.

Setup now reuses an in-flight pending secret, and the failure re-render rebuilds
the QR from that same secret. Parameters remain SHA1/6/30.


## PGP second factor: decrypt-based core, proven (login not yet wired)

Operator's design, better than my signature proposal: the server encrypts a random
challenge to the stored PUBLIC key and the user returns the decrypted plaintext.
Works with encryption-only keys (zero enrolment for vendors) and reuses
encryptToKey. No durable shared secret at rest and no client clock involvement,
removing the plaintext-seed exposure and the TOTP skew/stale-code lockout class.
ONIONSHOP-2FA: lives inside the ciphertext so delivery plaintexts cannot be
replayed as login proofs; comparison is constant-time and tolerates gpg's newline.
Migration 0031 adds users.pgp_2fa_enabled.

Enforcement seam identified: RequireRole in sessions.go:107, and the login branch
at auth_handlers.go:694 which already redirects to /login/2fa via pending_2fa_uid.
Recovery stance: admin recovery is console/DB access with a documented scriptlet.


## EMERGENCY 2FA RECOVERY (console/DB access only)

Policy: admin/mod/vendor require a PGP second factor; customer is optional.
There is deliberately NO helpdesk reset for an admin — that would be a
social-engineering path into the operator account. Recovery for ANY account,
including the operator's, requires shell access to the host:

    docker compose exec -T postgres psql -U onionshop -d onionshop -c \
      "UPDATE users SET pgp_2fa_enabled=false, updated_at=now() WHERE username='ACCOUNT'"

    docker compose exec -T postgres psql -U onionshop -d onionshop -tAc \
      "SELECT username, role, pgp_2fa_enabled FROM users ORDER BY role"

Losing a PGP private key is unrecoverable by design; this command is the escape
hatch. It is documented BEFORE enforcement is switched on, deliberately.


## PGP second factor: enrolment live (enforcement still off)

/account/2fa/pgp seals a fresh challenge to the account's stored public key and
accepts the decrypted plaintext. Challenges expire after 10 minutes on SERVER
time only, are single-use, and carry ONIONSHOP-2FA: inside the ciphertext. Works
with encryption-only keys, so vendors need no new key. The page carries no eyebrow
because TestNoDuplicatedIntroCopy forbids repeating layout copy.

Login, the role gate and TOTP removal are deferred until enrolment is proven.


## 2FA pass 2b prep: debug logging removed, gate defined (unmounted)

TOTP_DEBUG and its compose flag are gone; authentication codes are no longer
written to logs. RequirePGP2FA is defined with an exemption list that always
allows the enrolment page, key upload, logout and static assets, so mounting it
cannot strand a privileged account. Pinned by TestPGP2FAGateExemptions.

Still to land: login flip to the sealed challenge, mounting the gate, refusing
disable for privileged roles, and TOTP removal.


## 2FA pass 2b: login flipped to PGP, role gate mounted

Login branches on pgp_2fa_enabled; /login/2fa seals a challenge and submit verifies
the decrypted plaintext before establishing the session, reusing pending_2fa_uid
and RotateOnAuth unchanged. Failure re-seals. pgp_2fa_ok is set ONLY in
handle2FALoginSubmit — setting it in the plain login handler would have marked
unverified sessions factor-satisfied and defeated the gate.

RequirePGP2FA mounted after onionGate; exact-path exemptions plus /static/ prefix.
Disable refused for admin/mod/vendor, inserted after the handler's ctx/data/uid
declarations.


## TOTP removed from code and UI

handle2FASetup/Enable/Disable, every route referencing them, page_2fa_setup.html
and totp_params_test.go are gone. The account page's TOTP card is replaced by a
PGP-factor card. Unused imports (base32, crypto/rand, image/png, otp, otp/totp)
were resolved from compiler feedback.

totp_secret / totp_enabled / backup_codes columns and UserRecord fields are
retained deliberately: unused fields are legal Go, removing them requires lockstep
positional SELECT/Scan edits, and dropping columns is destructive. They are inert;
a dedicated migration can drop them later.


## Gate deadlock fixed: /captcha/ was redirected to enrolment

RequirePGP2FA did not exempt /captcha/{id}, so for a privileged UNENROLLED account
the challenge image request was redirected to the enrolment page and the browser
received HTML instead of a PNG. The enrolment page itself needs that image, so the
account could never solve the challenge required to enrol — a deadlock. Opening the
image URL directly showed the PGP setup page, which identified it immediately.

/captcha/ is now a prefix exemption, pinned by TestPGP2FAGateExemptions and verified
live with a privileged unenrolled vendor: the challenge URL returns image/png.


## Styled nginx offline page

nginx-generated failures (500/502/503/504) now serve deploy/nginx/offline.html:
one self-contained page with inline CSS and an inline SVG mark, no external assets
and no JS, because when the app is down its stylesheet is unreachable too. Copy
reassures that orders and escrow are preserved and asks for a retry rather than
repeated refreshing.

proxy_intercept_errors stays OFF so the app's own styled error responses pass
through unchanged; server_tokens is off; the page carries a no-store header and a
restrictive CSP that permits only its own inline styles. Verified by stopping the
app and fetching through nginx, then restarting it.


## Commission release path proven against the database

The 1% branch had never run: TestMoneyReleaseIsIdempotent uses an order with
bps=0, so the three-leg path was unexercised. TestMoneyReleaseWithCommission now
locks bps=100 on a cloned order, releases twice, and asserts vendor delta == net,
platform_fee delta == fee, escrow delta == -total, exactly one of each idempotency
leg, and a per-order signed ledger sum of zero. TestMoneyReleaseWithoutCommission
asserts bps=0 keeps the two-leg shape with no phantom fee leg.


## Money suite: was silently skipping; now runs against a disposable clone

moneyPool skips unless DATABASE_URL is set AND contains "money_test" — a deliberate
guard against mutating the real database. No such clone existed, so EVERY money
test (release/refund idempotency, withdrawal legs, append-only, stock restore) had
been skipping in all prior runs. Green gates were not validating money paths.

Procedure to run them for real (host can reach the Postgres container IP directly):

    docker compose exec -T postgres psql -U onionshop -d onionshop -c "DROP DATABASE IF EXISTS money_test"
    docker compose exec -T postgres psql -U onionshop -d onionshop -c "CREATE DATABASE money_test"
    docker compose exec -T postgres pg_dump -U onionshop --no-owner --no-privileges onionshop \
      | docker compose exec -T postgres psql -U onionshop -d money_test -q
    IP=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $(docker compose ps -q postgres))
    DATABASE_URL="postgres://USER:PASS@$IP:5432/money_test?sslmode=disable" \
      GOTMPDIR=~/.gotmp go test ./internal/server/ -run Money -count=1 -v

A run that reports SKIP for money tests must be treated as NOT proven. The commission
release test asserts vendor net, platform fee, escrow debit, one leg each after two
releases, and a zero signed per-order sum.


## Release proven over HTTP; checkout commission lock proven; solvency gap noted

The earlier "release" was a no-op: handleOrderRelease requires requireFriction
purpose "order" and redirects to /orders on failure, which the harness followed and
reported as 200. Using vetlib's submit (which solves the challenge) posts real legs;
the rehearsal now requires release: and vendor-credit: to EXIST before checking the
signed sum, because a zero sum over zero rows is false comfort.

A fresh order locks platform_fee_bps=100 at checkout, proven live. All pre-existing
orders remain grandfathered at 0.

Solvency: escrow2 holds less than total vendor obligations because earlier releases
were funded by the OLD onionshop wallet before the swap. Withdrawals must be sized
to the hot wallet's actual balance. A permanent invariant check (sum of vendor
balances <= escrow wallet balance) is worth adding before mainnet.


## Withdrawal request bug: 'pending' violated withdrawals_status_check

catalog_store.go inserted status 'pending', but the constraint permits only
requested/approved/paid/rejected, so EVERY withdrawal request failed with
SQLSTATE 23514. The INSERT now uses 'requested'. TestWithdrawalStatusVocabularyMatchesSchema
pins the literals in the INSERT to the schema vocabulary so the mismatch cannot
silently recur.

The handler also surfaced the raw Postgres error to the browser, disclosing table
and constraint names plus SQLSTATE. It now logs sanitizedErr detail and shows a
generic message, consistent with the rest of the codebase.

Note: the money suite is run against a disposable money_test clone in this pass, and
the gate FAILS if any money/withdrawal test skips.


## Admin withdrawal UI: vocabulary fixed and the payout action added

page_admin_withdrawals.html tested Status=="pending" while the schema uses
'requested', so Approve/Reject never rendered and every row showed "Processed".
Beyond the vocabulary, the template offered only approved/rejected — but the
handler's status=paid branch is the ONLY one that calls SendTransaction and posts
the vendor-debit/escrow-credit legs. There was no UI path to a payout at all.

Now: requested -> Approve/Reject; approved -> "Pay now" (status=paid) with an
explicit warning that paying broadcasts from the hot wallet and is irreversible;
terminal rows show Paid/Processed. TestWithdrawalAdminTemplateMatchesSchema pins the
template's status literals to the CHECK constraint and requires all three actions.

Note: payout has no friction challenge (adminOnly + CSRF only). Worth considering a
challenge on the single most sensitive money action.


## Over-draw guard was disarmed by the same vocabulary split

'pending' appeared in FOUR withdrawal places while the schema uses 'requested':
the ReviewWithdrawal state machine (which caused the 409 on approve), the admin
queue query, and BOTH outstanding-reservation sums (catalog_store.go:660 and
withdrawal_handlers.go:90). Because rows are 'requested', those SUMs always returned
zero — so a vendor could request their full balance repeatedly and every request
would pass. The visible 409 was the symptom; the disabled over-draw guard was the
real defect.

All four now use 'requested'. TestWithdrawalStatusLiteralsAcrossCodeAndTemplates
scans every non-test Go file and withdrawal template for status literals in
withdrawal SQL and fails on any value the CHECK constraint forbids, converting this
whole class of silent breakage into a build failure.


## Payout sent funds but posted no ledger legs (FK violation)

handleAdminReviewWithdrawal passed &wr.VendorID into RecordLedgerTx's ORDER-id
parameter. Withdrawals have no order, so ledger_entries_order_id_fkey rejected the
insert (SQLSTATE 23503): 0.2 XMR left escrow2 (tx 83d79278...) while the vendor was
never debited. The handler logged RECONCILE MANUALLY and the withdrawal stayed
'paid', so the books overstated the withdrawable balance.

Fixed to nil, matching every other call site. TestWithdrawalPayoutLedgerCallHasNoOrderID
pins the argument; TestMoneyWithdrawalPayoutPostsBalancedLegs proves the payout posts
a vendor debit and escrow credit that balance.

Also fixed: the admin template referenced .TxHash, which AdminWithdrawalView does not
have, causing a 500 on /admin/withdrawals. It now keys on Status.

OUTSTANDING: the paid withdrawal d3c5d577 still needs its legs posted so the vendor
balance reflects the 0.2 XMR already sent. Do not approve further payouts until then.


## Withdrawal payout reconciled

The paid withdrawal's missing legs were posted with RecordLedgerTx's exact key
format (prefix:direction:accountName) and ON CONFLICT DO NOTHING, so a retry of the
payout path is a no-op. Verified: two legs, per-tx signed sum zero, vendor balance
reduced by exactly the paid amount, chain amount matched via get_transfer_by_txid,
global sum zero, and no paid withdrawal remains unledgered.

The earlier attempt failed on a bare NULL in a UNION ALL being inferred as text
against a uuid column; NULL::uuid fixes it. ledger_entries carries a deferred
double-entry constraint trigger and an append-only trigger, both satisfied.


## Payout confirmed; escrow wallet restart behaviour is a real risk

The payout tx was in the daemon's pool with its key images registered, so the vendor
debit was correct even though the wallet showed the pre-payout balance. The escrow
wallet RPC has RestartCount=4 (clean exits, not OOM); on restart it loses unconfirmed
outgoing spends and cannot reconstruct them from the pool, so get_transfer_by_txid
returned "Transaction not found" and the balance appeared restored.

Consequences for mainnet:
  - SendTransaction can return a txid the wallet later cannot find. Payout verification
    must consult the DAEMON (in_pool or mined), never the wallet's local transfer list.
  - A stale wallet balance overstates spendable funds; sufficiency checks must not rely
    on it alone.
  - The repeated clean exits need a cause (restart policy / healthcheck / orchestrator)
    and the wallet's persistence must be verified across restarts.


## Money invariants automated; withdrawal addresses validated at request time

StartIntegrityMonitor checks every 5 minutes and logs loudly (never auto-corrects):
  1. paid withdrawals lacking ledger legs — the failure that left a vendor undebited
     while 0.2 XMR left the wallet;
  2. vendor obligations exceeding the hot wallet's unlocked balance.

Withdrawal addresses are now validated by the DAEMON (validate_address) at request
time and refused if their network differs from the running nettype, so a mainnet
address on a testnet stack is an actionable vendor error instead of an opaque 502 at
payout. The daemon is authoritative; no local base58 reimplementation.


## Integrity monitor mounted and observed reporting

StartIntegrityMonitor is launched beside `go StartPaymentPoller` in auth_handlers.go.
The earlier attempt missed the anchor because the call site is prefixed with `go `,
and the address-validation insert silently skipped — both now report loudly on an
anchor miss instead of implying success.

Confirmed live: the monitor logs the known solvency shortfall (vendor obligations
exceed the hot wallet's unlocked balance, a consequence of the pre-swap wallet
history). Withdrawal addresses are validated by the daemon at request time and a
foreign-network address is refused with an actionable message.


## Money-side effects detached from the request context

A payout failed (wallet EOF) and the compensating claim revert ALSO failed with
"context canceled" because it ran on the HTTP request context after the client
disconnected. The withdrawal was stranded at 'paid' with tx_hash NULL and no legs —
a terminal state that could never be reviewed or retried. The integrity monitor found
it within one tick.

The payout branch now uses a detached 60s context for the claim revert, the tx_hash
record and RecordLedgerTx. TestPayoutMoneyEffectsUseDetachedContext pins all three,
and TestWithdrawalPayoutLedgerCallHasNoOrderID now requires BOTH moneyCtx and a nil
order id.

The stranded row was rejected: nothing was broadcast (tx_hash NULL, escrow2 unchanged,
mainnet destination on a testnet stack). Request-time daemon validation refuses such
addresses up front.

Remaining audit: releases, refunds and fee postings share this hazard — any effect
that must happen because money moved cannot be bound to the caller's context.


## Release money effects detached from the request context

handleOrderRelease now runs PostEscrowRelease, the released-state flip and the order
notification on a detached 60s context, so a buyer closing the tab mid-release cannot
cancel the ledger post after escrow was credited. Pinned by
TestReleaseMoneyEffectsUseDetachedContext.

Refund and vendor-fee paths are printed by the same pass for the next audit; they
share the hazard and should be converted with the same rule.


## Refund money effects detached; batch loops deliberately excluded

refundOrder runs its broadcast, refund_tx record, PostEscrowRefund, stock restore and
notification on a detached 90s context scoped to ONE order. A cron shutdown or a
disconnected client can no longer abort the ledger post after funds were returned.

RunOrderCron is deliberately NOT given a function-level detached context: a single
deadline at the top of a loop over many orders would expire mid-run and break later
refunds. refundOrder detaches internally, and its refund_tx guard makes a retried
state write idempotent.

Rule: any effect that must happen BECAUSE money moved is never bound to the caller's
context, and the detached deadline is scoped to a single money operation.


## CAPTCHA text alternative: safe default and a mainnet startup refusal

docker-compose.yml set APP_ENV=production while defaulting CAPTCHA_TEXT_ALT to 1,
so a mainnet deployment from this file would have shipped machine-readable CAPTCHA
answers — defeating human verification on login, withdrawal and checkout. The only
guard was a warning log.

The default is now 0; a rehearsal stack must opt in explicitly (.env sets it for this
testnet dev box). AssertCaptchaSafeForNetwork runs at startup before the pollers and
calls log.Fatalf if the text alternative is enabled against a MAINNET daemon, retries
briefly while the daemon starts, and warns loudly if nettype cannot be verified.
Nettype is used rather than APP_ENV because it is the ground truth for real money and
does not break a testnet rehearsal.

Cleanup: the disposable money_test clone is dropped. The OLD onionshop wallet is
deliberately RETAINED — it funds the ledger obligations behind the reported solvency
shortfall, and deleting it would make that divergence unreconcilable.


## Repaired the compose edit; real settlement default verified

The previous pass replaced only the value text of the XMR_MODE entry, leaving the
"- " prefix in front of a comment and producing a null sequence entry (invalid
compose). It also exited without reverting. The line is now a single clean
`- XMR_MODE=${XMR_MODE:-rpc}` with comments above it, compose validates, and the
container resolves XMR_MODE=rpc.

Lesson recorded: anchor edits on the WHOLE line, and revert on every failure path
including validation failures — not just build/test failures.


## PGP-capable harness login (vendor and admin)

vetlib now solves the PGP second factor by shelling out to the host gpg keyring:
pgp_challenge_from extracts the armored block from /login/2fa, pgp_decrypt runs
`gpg --batch --decrypt`, and login posts the plaintext as pgp_response through
submit() so CSRF and the friction challenge are handled as usual. The private key
never leaves ~/.gnupg and nothing secret is written to the repo.

Proven by a gpg encrypt/decrypt round-trip for the enrolled fingerprint BEFORE wiring
it in, then live: devendortest logs in and renders /wallet; denicoman logs in and
renders /admin/withdrawals. Vendor and admin paths can now have automated regression
coverage instead of requiring a human in the browser.


## Address validation actually wired; validate_address endpoint corrected

Two defects: CheckXMRAddress was never called from handleWithdrawSubmit (a file-wide
string check had reported "already present"), so a mainnet-address withdrawal was
created; and /validate_address is not a monerod HTTP route (404) — validate_address is
a JSON-RPC method. The endpoint was determined empirically before implementing.

Now the handler calls it, verified by READING THE FUNCTION BODY BACK after the edit,
and proven live by the ABSENCE of a requested row for a mainnet address — not merely
by an error message. The slipped-through request was rejected.


## Test isolation fixed; retention login_history purge repaired

TestMoneyWithdrawalOverdrawOrdering passed in isolation and failed in the full suite
because it left a 'requested' reservation in the disposable clone: the next run saw
that reservation and refused the FIRST request. A test that only passes once proves
nothing. It now clears its own marker rows, registers a Cleanup, computes available as
balance minus reservations, and the suite is run TWICE against the same clone so
repeatability is itself asserted.

Real bug found in the suite log: the retention job's login_history purge referenced a
non-existent created_at column (SQLSTATE 42703), so it failed on every run and login
history was never purged. It now uses the table's actual time column.


## Commission disclosed to vendors on all three surfaces

Previously the fee appeared only in the admin settings template; the wallet showed a
net balance with no rate or total, and vendor stats showed "Gross Sales" implying the
vendor earned the gross. The ledger memo "net of platform fee" was the sole disclosure.

Now the wallet shows the rate in basis points and a running Commission Paid total;
each order page (vendor view) shows gross, commission and net with the locked rate;
/help/vendors documents that the rate is locked at checkout, deducted on release, and
never charged on refunds. Verified on the RENDERED pages.

Two implementation notes: the breakdown is populated AFTER data.Order is assigned (an
earlier attempt inserted before it and would have been overwritten), and no divf
template helper is used because none is registered.

Remaining: vendor stats still shows Gross Sales with no commission/net line.


## PGP second factor asserted, not assumed

vetlib.login now records pgp_2fa_used, and login_password_only posts credentials
without solving the challenge. TestPGPSecondFactorEnforced asserts both directions:
a full login must report solving a PGP challenge, and a password-only attempt must not
authenticate. Previously every harness login passed even if 2FA were bypassed.


## Vendor fee disclosure & account kind fix (Migration 0032)

Migration 0030 incorrectly copied the `kind` from `escrow` (which is `'asset'`) for the
`platform_fee` account instead of expressly setting it to `'revenue'`. Migration 0032
repairs this on existing and fresh databases.

`ComputeVendorStats` now calculates `CommissionPaidPiconero` and `NetEarningsPiconero`
from the double-entry ledger, and `page_vendor_stats.html` renders them alongside
Gross Sales and Released Earnings so vendors can fully reconcile their payouts.

Regression test `TestPlatformFeeAccountKind` permanently asserts the `platform_fee`
account remains classified as `'revenue'`.


## Fee grandfathering as code policy (no fabricated rows)

The vendor_fee_payments CHECK constraint forbids amount_piconero=0, proving the table
only records real invoices; a zero-value settlement row is impossible by design.
Grandfathering is therefore policy in vendorFeeSettled: a profile whose created_at
predates site_settings['vendor_fee_usd_cents'].updated_at was never issued an invoice
and is settled; vendors created after a fee change must still pay. Operator fee
changes can no longer lock out existing approved vendors.

ErrFeeRequired handling (sentinel, vendorRow branch, stats redirect, products message)
is committed this time; TestVendorFeeGrandfathering pins the policy both directions.


## Overpay refund Option C — Pass 1 (schema + policy core + tests)

Migration 0033 adds overpay_refunds, overpay_dust (per-beneficiary/per-address),
vendor_payout_addresses (PGP-signature committed), and operator-configurable policy
defaults. overpay_policy.go implements the Option C gate: kill switch, value-scaled
confirmations (3/5/10/20), fee deducted from excess at x1.2 margin, dust accumulation
below 0.005 XMR, per-refund auto cap 1 XMR, global daily cap 10 XMR circuit breaker,
above-cap -> semi-auto proposal. Config precedence: .env > site_settings > default.
XMR env values parsed with parseDecimalUnits(v, 12). Migration applied via psql -c
argv because the host /tmp is hardened (noexec); no temp files are used anywhere.

Nothing is wired yet: poller integration, admin panel fields and vendor payout-address
commitment UI are Pass 2. Regression tests pin the decision table both directions.


## Overpay Option C — Pass 2 (store + detection + broadcast + tests)

overpay_store.go implements EvaluateOrderOverpay: excess = observed - expected on paid
orders; pre-committed checkout refund_address only; reserve legs mirror PostEscrowRefund;
dust accumulates per buyer+address; above-cap -> proposed (semi-auto); auto -> broadcast
via provider.SendTransaction then settle legs; daily-cap circuit breaker; idempotent
per order. Regression tests pin auto-settle, dust accumulate, above-cap proposal and
re-evaluation idempotency against the money_test clone. A usage-derived import guard
now runs before gates so unused/missing imports cannot recur.

Wiring into pollPayments and the admin exception queue, vendor-fee overpay, payout-address
commitment UI and admin config UI are the next step (bodies printed below).


## Overpay Option C — Pass 3a (real detection + conf gate + completion, un-skipped tests)

Ground truth showed overpaid orders stay awaiting_payment with payment_flag='over', so
the store now acts on that flag, gates on value-scaled confirmations, and completes the
order to escrow for the EXPECTED amount after the excess is refunded. pollPayments'
over-branch calls EvaluateOrderOverpay. DB tests run against a fresh money_test clone
and any SKIP fails the pass (previous green was vacuous). New test pins conf-gating.


## Overpay Option C — Pass 3f (dust ownership: sweep is sole consumer)

The per-order decision previously added accumulated dust into its total, so a second
overpay could auto-settle using dust while leaving the dust row and prior accumulated
obligations untouched (double-count). Dust is now owned solely by SweepOverpayDust,
which runs each poller tick; the per-order decision passes dust=0. The sweep test asserts
no auto-settle before the sweep, then sweep settles both members and zeroes dust.


## Overpay Option C — Pass 4 (admin queue + config panel, poller-side spend)

/admin/overpay lists proposed/exception/failed/approved/accumulated obligations and a
policy form (kill switch, caps, dust min, fee estimate/margin, confirmation tiers).
Approve marks 'approved'; the poller's BroadcastApprovedOverpays settles it, so admin
handlers never hold the wallet provider. Config saves to site_settings (env still wins).
Test pins approve->broadcast->settled. Live assert: admin queue renders and config saves.
Import guard now strips /vN module suffixes (chi/v5 -> chi) to avoid false positives.


## Overpay Option C — complete (fee-test isolation finished)

The exception test now clears verified payout addresses left by the auto test on the
shared clone vendor, so "no pre-committed address" is actually true. Twelve tests, zero
skips. Option C is complete end-to-end: order + vendor-fee overpay refunds, dust sweep,
semi-auto admin queue, operator config panel, per-refund cap + daily circuit breaker,
PGP-verified payout destinations (address-bound decrypt challenge), all test-pinned.


## Pre-mainnet gate 2 (wallet-RPC DIGEST authentication)

Digest RoundTripper wired into provider + monitor; --rpc-login on escrow + payer; unauth 401;
wallet opened by discovered filename/password; authenticated get_balance ok; app healthy.


## Pre-mainnet gates 3-4

Gate 3: precise form/button targeting for ship/release/withdraw/review; full chain released
+ withdrawal paid; overpay auto + semi-auto settled; zero unbalanced legs.
Gate 4: preflight + runbook (MANUAL ceremonies).


## CAPTCHA size regression: forced aspect-ratio removed

A later commit added aspect-ratio:5/3 to .captcha-img, forcing 90px height on a wide/short
challenge PNG (original: width:150px;height:auto). Removed the forced ratio so the image
renders at its natural proportion; width stays 150px. Verified via the harness base (nginx
binds the Whonix interface IP, so loopback curls return 000): served shop.css now equals the
repo byte-for-byte and /login carries the widget. Served==repo is asserted, not assumed.


## Pre-mainnet gates 1-4: GREEN

All four automated gates asserted (non-vacuous):

1. **Solvency** — escrow funded from the rehearsal payer wallet (not mined to escrow);
   vendor obligations <= hot-wallet unlocked; zero unledgered paid withdrawals.

2. **Wallet-RPC authentication** — `--rpc-login` on escrow + payer wallets; digest
   RoundTripper (RFC 2617, MD5, qop=auth) wired into provider and money_invariants;
   unauthenticated calls rejected, authenticated get_balance succeeds.

3. **Full-chain rehearsal** (PGP harness: vendor=devendortest, admin=denicoman) —
   checkout with real testnet refund address -> payment detected -> escrow -> ship ->
   release -> withdrawal -> admin review -> paid with ledger legs + tx hash;
   overpay auto-settle below cap; overpay semi-auto above cap with admin approve;
   zero unbalanced tx_refs.

4. **Preflight** — cert SAN matches onion host; no published wallet ports; zero swap
   lines.

## Remaining (MANUAL, cannot be scripted from here by design)

1. **Airgapped view-only wallet ceremony** — address + private view key + restore height
   recorded; spend key remains offline. Ceremony hash recorded in STATUS.md.

2. **Peered stagenet rehearsal** — private testnet is a proxy, not a substitute.
   Full chain on peered stagenet with real confirmations + dust sweep.

3. **Backup restore drill** — offline age identity decrypts a fresh backup into a
   scratch host; row counts and ledger balances verified against the source.

4. **Tor Browser acceptance pass** — clean profile against the real onion hostname;
   exact SAN match (no warning bypass), gate friction, CAPTCHA, PGP 2FA login for
   vendor and admin.


## Order-flow messages: 0036 drop filter fixed (contains-match UNIQUE)

indexdef begins with CREATE UNIQUE INDEX, so a prefix LIKE 'UNIQUE%' matched nothing and the
pair-only index survived. 0036 now uses contains-match, excludes pkey, drops threads_pair_idx,
and adds per-(pair,order) uniqueness. notify select-then-inserts per order; copy rewritten per
party; overpaid split buyer/vendor + Option-C aware; overpay notifications; audience test green;
live chain messages dumped sender -> audience.


## Copy audit pass 2: all stale overpay copy rewritten

Rewrote every template carrying "flagged for manual review" / "do not ship yet" / shouted
OVERPAID/UNDERPAID: buyer pages describe automatic excess return (operator only for larger
excesses); admin help describes the queue, cap, dust sweep. Remaining audit hits (tone/dev
leaks) listed below for review:



TestUICopyCurrent guards the stale phrases; live pay page asserted carrying new wording.


## Buyer orders overview: status-coherent actions + human labels (exact anchors)

Action cell rewritten role-aware and status-aware: vendor Manage; buyer awaiting -> View and
pay (/orders/id/pay); shipped -> Review and release; disputed -> View dispute; all other
statuses -> View order. Badge text humanised (Awaiting payment, In escrow, Shipped, Released,
Cancelled, Refunded, Disputed, Underpaid, Overpaid) while statusBadge keeps the raw enum for
colour. Live per-row assert: no pay affordance on settled rows, pay present on awaiting rows.


## Message visibility verification (precision)

Buyer inbox preview showed vendor-audience copy ("...is yours after fees... ready to
withdraw") after the buyer released payment. Dumped every messages query, the thread rows
with sender/audience/read_at, and both parties' live previews. Diagnosis: inbox preview /
thread / unread queries do not filter messages.audience, so vendor-only messages surface to
the buyer (and count as unread). Buyer-sees-vendor-copy=True. Fix next: visibility predicate
(viewer = sender OR viewer = audience OR audience IS NULL) in inbox preview, thread list and
unread count, plus a regression test.


## Message visibility: historical backfill

Old system notifications carried sender=party, so the corrected visibility rule still showed
vendor copy to buyers for pre-fix rows. 0037 now backfills sender_id=NULL for all
audience-NOT-NULL messages (system notifications); human replies are thread-wide (audience
NULL) and keep their sender. Live previews asserted per party.


## Newlines honoured (served assert corrected to harness base)

.u-prose{white-space:pre-line} on prose leaf elements; served CSS and thread page asserted via
the harness base (nginx binds the Whonix interface IP, loopback curls return 000). User
Enter/CR now renders as line breaks in messages, listings, disputes, reviews, instructions.


## Newline fix repaired (group-index corruption)

First tagging pass used a capturing LEAF alternation, shifting regex groups and emitting
malformed tags (stray class="..."> rendered as text). Restored pre-newline templates and
re-tagged with non-capturing LEAF and correct indices; .u-prose pre-line preserved. Served CSS
and thread page asserted clean (no stray attribute text) via harness base.


## FX "stuck at 350": rehearsal operator override unpinned

XMR_USD_RATE=350 was written by gates_3d as a rehearsal convenience; the operator-set rate
outranks the live feed, so it never moved and the badge mis-credited coingecko. Unpinned when
the feed is healthy; fx-note label is now source-aware (operator-set vs feed). Served rate
asserted feed-driven (not the pinned 350) when the feed is up.


## /messages/clear 500: stale schema reference fixed

handleClearInbox queried non-existent message_threads(buyer_id,vendor_id); rewritten to the
real threads(participant_a,participant_b). thread_hidden ensured (0038). Other stale
message_threads references replaced. Live: authenticated clear returns <500 and inbox reloads.


## Page-head alignment crisp

.page-heading/.section-heading switched align-items:end -> start and lede margin zeroed, so
the title and description share one top line instead of the 1-line h1 bottom-aligning against
a 2-line lede. Served CSS asserted.


## Header crisp: single nav rhythm + single session-control scale

Removed the flex spacer that opened a gap between Search and Cart; tightened nav gap and
unified nav link padding/type. Session bar controls (currency pills, Messages, Log out) now
share one 2rem pill height and .8rem type; fx-note aligned on the same centre line. Served CSS
asserted.


## Live FX left of session controls + bold (combined-class anchor)

fx-note relocated to first child of the header-inner session-bar-inner wrapper; flex order 0;
font-weight:800, full-contrast, .8rem. Live assert: fx precedes currency controls; served CSS
carries bold rule.


## FX note text: "via Tor" removed

Live FX note now reads "1 XMR = $X (live feed, N min old)" — source + age only, no transport
detail. Served note asserted free of "via Tor" and carrying "live feed".


## Build unblocked: syntax frontend fetch removed

`# syntax=docker/dockerfile:1` forced a Docker Hub frontend fetch whose TLS handshake times
out over Tor. Removed the directive; the built-in BuildKit frontend builds the Dockerfile
unchanged. Rebuilt, deployed; grounded apply + fee invoice asserted against the DB.


## /withdraw grounded in the real flow

origin/main has NO withdraw template: mountPage("/withdraw","withdraw") rendered nil (500) and
POST /withdraw was a friction-only placeholder. The real withdrawal UI is the wallet form
POSTing /wallet/withdraw. GET /withdraw now redirects to /wallet; placeholder POST removed;
the form wrongly inserted into the admin review page removed. Live: /withdraw lands on the
wallet withdrawal form; admin review page carries no stray /withdraw form.


## Sitemap removed; REAL menus audited against routes

The footer sitemap was the wrong artifact (duplicated menus, bad layout) — removed with its CSS.
Audited the existing Account/Admin dropdowns and page-level links against the corrected route
set; unreachable coded options were added INTO the existing menus (admin/account) or the vendor
hub, with human labels; ugly labels (Pgp/2fa/New) humanised. Live: no sitemap, admin menu covers
previously-orphan admin pages, /account renders its own content.


## Personal phrase relocated to header left cluster + subtle eye-catcher

The anti-phish phrase moved out of the Account dropdown into the header's left cluster, right
after the brand (same start/height), signed-in only. Minor animation: entrance lift, breathing
success-tone glow, occasional sheen sweep; all disabled under prefers-reduced-motion. Live
assert: phrase sits between brand and nav for signed-in users, absent anonymously, no menu dup.


## Credential state established with rate-limit awareness

Earlier intermittent login failures were consistent with the login rate-limit bucket, not
bad passwords. After a 65s cooldown, probed candidates with reasons printed; established the
compliant passphrase, synced vet/roles.json (untracked), and re-asserted COOP/COEP. Harness
scripts must pace logins (>=6s apart, cooldown after bursts) to avoid false negatives.


## Usability asserts corrected (sessions)

dot-label asserted via admin nav (maintenance link is admin-only); register headline asserted
via anonymous /register (signed-in /register redirects). All usability/UX/copy items live:
skip-link, aria-pressed currency, phrase without checkmark, admin dot text label, anti-phish
pairing, register value-prop. Field-level errors + disputes nav badge remain the Go-data pass.


## Account lifecycle surfaced; forgot-password guidance honest

Change password / Close account now appear in the Account dropdown (previous insertion anchor
missed). Login page states there is no email reset by design and points to a support ticket
for admin-verified recovery. Live asserts: field-level register error, login username
retention, account menu entries, disputes nav, captcha image no-store.


## Header tier made self-explanatory and coherent

Tier badge now uses the same pill grammar as the personal phrase with an explicit "Your tier:"
label on the left; onion tone distinguishes reputation from the phrase's trust tone; no animation
on the tier (the phrase keeps the subtle eye-catcher). Live: label inside the tier pill, phrase
intact, both in the header left cluster.


## Login anti-phish copy de-duplicated

Removed the Safety reminder card, the no-personal-phrase panel and the duplicate form-help line;
the lede carries the single onion+phrase instruction and the functional step-2 phrase mirror is
untouched (it is the verification mechanism, not copy). Accounts without a phrase are guided by
the header badge + Settings & Security after sign-in, as the user noted. Two-step live asserts:
no redundant blocks, lede once, mirror present for phrase-bearing accounts.


## Admin navigation complete

Admin dropdown filled from the discovered /admin GET route set; dashboard quick links inserted
inside the body define (previous append landed after {{end}} and never rendered). Live: every
admin GET route reachable from the admin menu or dashboard.


## Login friction hotfix

Two-step login reproduced the challenge-failed banner; bisected to the step-1 session rotation
leaving a stale pendingTokenKey (captcha bindings minted against the old token) and/or dedupe
cutting hidden captcha fields. Applied the proven fix (pending rebind after rotation; friction
partial restored if missing); rotation reverted only if reproduction still failed. Live:
two-step login completes and single-step harness login works.


## Browser-style duplicate-field login verified

Raw POST parses every input tag (value optional), sets username explicitly, and submits an empty
captcha_answer followed by the filled one: server accepts (last-non-empty reader), step 1 renders
the phrase stage. Single friction block and two-step login re-asserted.


## Microcopy winks deployed

Footer: "© 2026 OnionShop. We don’t know where you are, but we hope you’re enjoying your
purchase." 404: "We can’t find that page. Then again, we can’t find you either, so we’re even."
Both asserted on served pages (signed-in 404 render path).


## Footer unified: one container, one rule

The copyright wink moved inside footer-inner (it had been appended outside the container, at the
page edge) and lost its own border-top (the second horizontal line). Single top rule, single
left alignment, italic dim second line in the same typographic voice. Structural live assert:
footer-copy inside footer-inner, exactly one occurrence, no border in its rule.


## Footer centred: both lines, one axis

footer-inner is a centred column (align-items:center + text-align:center); the link row and the
copyright wink share one centre axis, one top rule, one typographic voice; the wink wraps at
46rem so it reads as a deliberate second line rather than a stray block. Live-asserted on the
served CSS and page structure.


## FX fail-closed done precisely (damage reverted)

Reverted the regex-damaged files to origin/main, then exact-anchor surgery: GetRate and
USDCentsToPiconero return errors (missing/zero rates, non-positive amounts); the two handler
callers use their existing fail-closed idioms (checkout rolls back orders and fails; vendor fee
refuses); Format renders an em dash instead of a guessed fiat price. Regression tests pin
missing-rate errors and the USD identity. Step-1 session validation and header single-source
re-verified live against the compiled const.


## Pay render test fixed (per-page body define)

The test now composes layout + non-page extras + only page_pay.html, mirroring buildTemplates;
previously parsing all pages let the last body define win and rendered the wrong page. The test
asserts the explained 30s auto-refresh, matching meta, valid lede, rendered address and manual
refresh control. Login step IDs and aria-pressed re-asserted live.


## COPYWRITING_TASKS.md processed and removed

Applied 2 copy edits parsed from the pushed document (old->new pairs, template-scoped where
headed); gates green; rebuilt; each edit live-asserted on its route. Deferred anchors: Your Cart.
The task document was deleted after implementation, as authorised.


## High-severity money fixes green and live

failClosedProvider returns errProviderClosed from every method; clone-DB gates green (transfer
aggregation, compensating stock rollback, provider fail-closed in production, vendor-fee
settlement gate). Live buyer/vendor pages healthy.


## Deployment drift reconciled into main

The uncommitted local work (intro gate and improvements) was build-gated, staged per-path (never
CRED/scripts), committed, rebased onto origin/main (PR #59 + task snapshot), re-gated on a clone,
rebuilt, live-sanity green, and pushed. Main now matches deployment.


## Medium batch (5-15) CLOSED with structural success assertions

Signed-in asserted as HTTP 200 without a login password form (post follows redirects; layout has
no assumed logout label). Buyer two-step login and vendor post-failure retry green. All eleven
medium items pinned; gates green; explicit staging; pushed.


## Lower-priority batch (1-15) CLOSED

Stray matched lines removed; consumeBackupCode retains its original full-scan idx semantics
(no early exit, constant-time compare per code). Template layout check is a true prefix test.
All fifteen items addressed (7/11 deferred with evidence for schema-grounded follow-up). Pins,
clone gates, login rehearsal green; pushed with explicit staging.


## Item 11 closed; item 7 ground truth captured

overpayFeeEstimate cached per poll cycle (deterministic across polls; operator changes apply at
next refresh, logged); dust stored gross, fee applied once at sweep — documented and pinned by
TestOverpayFeeDeterministicAcrossPolls. baseData exact queries printed as CTE ground truth for
the item-7 rewrite. Gates + rehearsal green; pushed.


## Final audit: committed and pushed, full suite green

Item 12 re-diagnosed: the pinned TestAbsoluteExpiryRenewsStaleSession requires renew-on-expiry,
and the original createdKey restamp already prevents per-request churn; destroy-only reverted.
Full server suite green on clone; remaining drift carried forward with explicit staging and
pushed; helper scripts removed; CRED ignored. Tree clean, HEAD == origin/main.


## Workspace resync verified

origin/main audited for gate.go (onionGate/handleGateContinue) and the four money fixes; missing
pieces recovered from the newest git ref containing them (no reconstruction). FULL go build/vet/
test ./... green on a disposable clone BEFORE pushing. Fix branch pushed and main fast-forwarded.


## Audit batch closed on a FRESH clone

Unused imports removed; clone recreated from a fresh dump before gating (prior overpay failures
were stale-clone artifacts, not code defects). Full go build/vet/test ./... green; dust claim-
before-broadcast, settle retry+ALERT, failed-liability retry, dailySpent fail-closed, fee
fail-closed, DeleteCtx mirror non-fatal, single cancel owner, formatFiatWith clamp, poller
once-guards, alerted writes, liveRates XMR, single-owner pin. Rehearsal green; pushed.

## Current state & open items (2026-12-10)
Feature-complete and gate-green: escrow/commission/overpay/stock invariants, withdrawal-legs and breaker CI regressions, confirmation policy + mainnet guard, staff commerce exclusion, alert queue + ack, volatility breaker + console panel, help content refresh, CSS-only tooltips, SQLi audit + least-privilege session role.
Historical backlogs (AUDIT, FIXME 1-4, TASKS, COPYWRITING_TASKS, Qwen) archived to docs/archive/; PRODUCTION_READINESS.md carries the live pre-mainnet evidence checklist (wallet ceremony, CI smoke, readiness probe, cert SAN, isolation/recovery drills, digest pinning, enumeration review, feed sidecar + staleness alerting, secret rotation).

- U-40 (2026-12-10): /healthz carries X-Health-DB/Redis/Feed-Age component headers; scripts/smoke.sh compose gate (GET probes on published NGINX_BIND_IP, exact single-occurrence headers, 301/405/dotfile/uploads CSP, redis-down 503, postgres-down fail-fast proven by refusal log + no 200, nginx refresh after app recreate); CI job `smoke` on fresh volume. Gate caught real defects: location add_header inheritance gap and duplicate COOP/COEP from unhidden upstream copies — repaired and re-verified in effective config.

- U-41 (2026-12-11): strongest TLS 1.3 posture — Ciphersuites TLS_AES_256_GCM_SHA384 only, Groups secp384r1, cert P-384 key signed SHA-384 with exact ONION_HOST SAN (regenerated); smoke gate asserts live negotiation (cipher/group), SAN match and curve; config pinned by unit test. Clean-profile Tor Browser check remains an operator step.

- U-42 (2026-12-11): fx staleness watchdog (60s tick, site_settings feed_stale_min default 30) raises a deduped HIGH alert when no fresh quote arrives and an info alert on recovery; checkout already fails closed. Regression uses per-phase oracle resets (ApplyFeed is monotonic); severity vocabulary pinned to {info,high,critical} by source scan after the CHECK rejected an invented 'warning'. Live proof with a 1m threshold against the running sidecar.

- U-43 (2026-12-11): verify-only warrant canary (pinned offline pubkey CANARY_PGP_PUBKEY; server never signs). Monthly offline-signed clearsigned statement at /canary.txt + /canary; admin /admin/canary verifies-before-store; exact-sentence incident stop (constant-time, hard shutdown reason=incident, no key destruction). Dead-man's-switch: lapsed -> 7-day banner -> durable shutdown (reason=canary, breaker won't auto-clear); fresh clears only its own pause, never incident. OWNER/THEBACKUPOWNER in .env (identities off-chat). Regressions: sign/verify good/tamper/wrong-key/no-deadline, enforcement machine, durable apply, panic exact-match, route-mount (handler-signature vs NotFound-303). Test bind-guard uses RFC5737 documentation IP.

- U-44 (2026-12-11): clarified + closed the feed-display window. $150 was removed from SETTLEMENT (SettlementReady fails closed); the labeled built-in default remains only as honest display provenance. The smoke redis stop/start regression wipes non-persistent Redis (fx:rates), leaving the labeled default until the 15-min sidecar tick; smoke now restarts fx-feed (publishes on boot) after redis recovery and asserts X-Health-Feed-Age returns numeric, leaving the stack fully ready.

- U-43 follow-up (2026-12-11): Canary nav entry added to the IsAdmin group (page existed but was linked nowhere — handler proofs passed while operators could not find it); layout-source regression pins the link inside the admin gate; live proof asserts the dashboard renders it.

- U-45 (2026-12-11): register enumeration review — path already hardened (generic create-failure copy for ALL errors, captcha before uniqueness, argon2 before create, 250ms enumEqualize floor, 3/hour bucket, no pre-check endpoint); open box was stale. Permanent drift pins (ordering, floor, copy vocabulary, hash-before-create, bucket, no /register/ sub-path) + live parity probe (existing vs fresh username without captcha: identical challenge copy, >=250ms, zero rows created). Login step-1 phrase display remains the documented anti-phishing trade-off (SECURITY_AND_OPSEC 4.2), rate-limited.

- U-46 (2026-12-11): image digest pinning verified against registry manifests for all five external images (nginx/postgres/redis/monerod/wallet-rpc; two via local RepoDigest match when the registry probe timed out); stale 'tag-only' comments corrected. Drift pins: compose source (every image: line @sha256:, the local app image value exempt) + smoke resolved-config check exempting local images by structure — build-section services AND services reusing a build-produced image (caught both the build-only backup service and fx-feed riding the app image) — and catching WALLET_RPC_IMAGE env overrides. Refresh procedure recorded in SECURITY_AND_OPSEC.

- U-47 (2026-12-12): admin console grouped into four hubs — Finance (orders/overpay/withdrawals), Security (canary/audit/alerts/users+sessions), Operations (maintenance+volatility/preview/categories/settings/vendor queue), Support (tickets/disputes). Each hub is a landing page (accent hue, icon, descriptions, live status chips from AuthData) AND a nav dropdown; Dashboard stays top-level; dashboard flat link row replaced by hub links + Admin Guide. Guards unchanged (hubs admin-gated, pages keep their own). Regressions: hub routes mounted (guard signature vs NotFound), nav dropdown coverage, exactly-one-hub template coverage, dashboard hub links; live proof clicks through every hub's first page and blocks anon.

- U-48 (2026-12-12): category rename — POST /admin/categories/rename (admin guard, honeypot, 2-50 char validation mirroring create, fail-path re-renders list with fresh challenge). Display name only: slug is the URL identity and stays stable; no invented name-uniqueness (schema uniques slug only). Audited category.rename with json-marshalled old/new. Regressions: real row transition + slug stability + sibling untouched + unknown-id ErrNoRows; GET-405 mount proof. Live proof: form rename renders new name, DB row transitions, short name 422 leaves row intact, audit row exists.

- U-49 (2026-12-12): category slug rename — POST /admin/categories/rename-slug (admin guard, honeypot, shared validateCategorySlug extracted from create so both paths enforce identical rules). Slug is the URL identity: rename breaks old /category/slug links (surfaced in UI + flash; no redirect shim, recorded in DECISIONS); products reference category id so listings stay attached. UNIQUE collision -> distinct 422, mutates nothing; audited category.rename_slug json old/new. Regressions: slug transition + name/sibling stability + collision-no-mutation + unknown-id ErrNoRows + validator cases + GET-405 mount. Live proof: new slug 200, old slug 404, collision 422, invalid 422, DB+audit asserted.

- U-50 (2026-12-12): admin dashboard layout + truth — five stat cards on a dashboard-scoped auto-fit grid (no orphan fifth card); stray Maintenance link moved out of the Total Users card into Quick Actions; Preview folded into the action grid; hub row moved inside the layout section as a labeled Console areas group (was rendering outside </section>, misaligned). Open Orders/Open Disputes were HARDCODED 0 with 'Coming soon' — now live dashboardCounts() (open = awaiting_payment/in_escrow/shipped; disputes resolution IS NULL, same predicate as console/nav) with links to the shipped consoles. Regressions: structure pin (5 cards, auto-fit class, nothing outside section, no Coming soon, preview in grid), handler wiring pin (no =0,0), live delta proof (flip an order status -> count moves by exactly one; reopen a resolved dispute -> +1; empty orders table fails loudly). Live proof: rendered numbers equal DB counts.

- U-51 (2026-12-12): dashboard count delta proof made unconditional and side-effect-free — fixture order + dispute in a transaction that always rolls back; walks insert->in_escrow->shipped->released and dispute open->resolved->reopened, asserting the count at every step; resolution vocabulary read from the live CHECK (pg_get_constraintdef), failing loudly on drift; post-rollback zero-leakage + baseline assertions. Isolation fix: dashboardCounts now takes a minimal QueryRow interface satisfied by pool AND tx — the first version read the pool while fixtures lived uncommitted in the tx, so Read Committed made every move assertion a vacuous zero (the test was its own false negative). Also repaired a mis-scoped replace that had renamed the dashboard handler's pool reads.

- U-52 (2026-12-12): Onionshop.sh operator lifecycle script (repo root) — start/stop/restart/status for the whole compose stack. start=up -d + structural readiness proof (published NGINX_BIND_IP GET /health, db/redis ok) + nginx reload (socket inode) + fx-feed restore with numeric feed-age assertion (U-44 rule); stop=graceful compose stop -t 30 + zero-running assertion; restart=ordered stop->start; status exit 0 ok / 2 degraded / 3 stopped. stop/restart need typed yes or --yes; non-tty without --yes refuses (proven: refusal left the set untouched). ORPHAN FIX: compose stop only manages default-config services — the rehearsal payer-wallet (overlay orphan) survived the first stop and the zero-running assertion caught it; stop now directly stops remaining running project containers and start restores exited project containers, so a cycle preserves the full set (proven: post-start running count equals pre-stop). No git ops, no secrets echoed, volumes preserved.

- U-53 (2026-12-12): backup sidecar graceful shutdown — ash as PID 1 had no SIGTERM handler, so every stop burned the full grace and SIGKILLed (proof: baseline 30s/exit 137). Trap TERM/INT + background sleep/wait makes idle stops instant and clean (proof: <10s/exit 0 + shutdown log line); ash defers the trap during a foreground run_once, so an in-flight dump/encrypt finishes before exit; stop_grace_period 120s on the service lets the default stop path honor that (Onionshop.sh -t 30 deliberately overrides for fast whole-stack stops). Bind-mounted script — recreate, no rebuild. Job-not-broken proof: fresh cycle reaches done: after recreate and after restart (--since log waits, no stale-line greens).

- U-54 (2026-12-12): canary operations runbook in SECURITY_AND_OPSEC.md — full admin procedure: airgapped v4 Ed25519 sign-only keygen (40-hex guard; Ed448/v6 unsupported), single-line base64 pin + recreate-not-restart reload, monthly SHA512 clearsign + verify-before-store publish, lapse semantics (7-day banner -> durable reason=canary shutdown; fresh clears only its own pause), exact-sentence panic (reason=incident, manual recovery, no key destruction), annual rotation as the quantum mitigation, offline custody, troubleshooting. Development activation verified live: 40-hex fingerprint rendered, /canary.txt 200 clearsigned with future Next-Update, no lapse banner. Readiness updated: production-host activation + restore drill remain.

- U-55 (2026-12-12): admin refund reconcile for the refund_unknown latch — settle (wallet-truth-first; searches out+pending+pool because an unconfirmed broadcast is still a broadcast; never sends; lookup error fails closed) and rebroadcast (typed REBROADCAST attest; reuses refundOrder which re-arms on ambiguity). settleRefundBroadcast mirrors refundOrder post-send effects. Repaired force-cancel UPDATE (duplicated paid_at + literal backslash-quote) and its audit insert (bare string into jsonb failed silently since inception — now marshalled, errors logged, live-proven). Canary console distinguishes unset from configured-but-unreadable. Rehearsal root causes found and fixed: mainnet donation address on a testnet wallet crashed wallet-rpc via OpenAlias fallback; mining had stopped so pool txs never confirmed and the crash-lost spend records caused double-spend rejections. Mining restarted, pool drained, wallet refreshed; both latched orders resolved by wallet truth with balanced legs, audit and alerts; zero latches remain.

- U-55 rehearsal correction (2026-12-12): the run that published e8e4a83 reported 'latched orders: 0' — its live loop was VACUOUS (the earlier definite-failure run had cleared the latches and cron auto-refund resolved both orders once mining resumed). Corrected with a self-fixturing rehearsal: fixture A carries an amount+destination matching a REAL existing wallet out-transfer, proving settle finds it, records that exact tx, posts balanced legs and refuses a second settle without sending; fixture B carries a unique amount, proving settle-not-found and wrong-attest are state-preserving and the attested rebroadcast sends exactly once (64-hex tx, balanced legs, refunded, audit). Seven assertions, all must pass; fixtures cleaned afterwards. Rule recorded: a rehearsal with zero latched orders is not a proof.

- U-56 (2026-12-12): definite refund send failures are no longer silent — alertOnce(severity,kind,stableKey,...) inserts one row per key while unacked and re-arms only after an operator ack (alertf's 10-minute dedupe would emit ~24 rows/day against the hourly cron). Wired into refundOrder's ELSE branch only; the ambiguity latch path is untouched. Regressions: three calls collapse to one row, ack re-arms, and a source pin proves alertOnce sits in the definite branch. Live proof: a fixture whose amount exceeds the wallet balance produces a real DEFINITE failure (no coins move, no latch, no tx, no legs) — first attempt raises exactly one alert, repeat raises none, after ack one fresh unacked alert appears. Two earlier alarms retracted after reading ground truth: checkout ALREADY validates refund_address (CheckXMRAddress + DaemonNettype) and is its only writer, so pre-send validation is redundant; the aged 'shipped, zero legs' orders are within their inspection window (auto_release_at 2026-12-27, not due) — legs post at release, not ship.

- U-57 (2026-12-12): two misleading comments corrected. (1) monerod's 'TODO: REPLACE PLACEHOLDER DIGEST' was stale — U-46 registry-verified that digest; comment now points at the deliberate-bump procedure. (2) The schema's 'auto_release_at = shipped_at + 14d' was wrong: the window is the shipping option's eta_days (fallback 14, clamped 1..60) PLUS escrowGraceDays=3, so the observed 33 days is a 30-day eta + grace, not a defect or an extension. Extracted autoReleaseDeadline(now, etaDays) as the single source (semantics unchanged; ship no longer computes it inline) with boundary regressions (30->33, 14->17, 1->4, 60->63, out-of-range->17) and a pin against inline duplication. Live proof: every shipped order's observed window equals eta+grace, and the resolved compose image is still digest-pinned. FINDING (not patched here): handleOrderExtend sets auto_release_at = now+7 rather than existing+7, so extending early SHORTENS the buyer's inspection window despite the 'seven more days' copy — tracked as U-58.

- U-58 (2026-12-12): buyer inspection extension no longer shortens the window. handleOrderExtend set auto_release_at=now+7, REPLACING the remaining window instead of adding to it — on a 33-day window a day-1 extension released vendor money 25 days early, and rehearsal order 7c3eebaf (eta 7, promised 10d) actually auto-released at 7d. Rule now max(existing+7d, now+7d): adds to the deadline, with a now+7 floor so extending an overdue order still buys real time. Extracted extendDeadline (pure) + extendOrderDeadline (read + guarded write); the UPDATE refuses a second extension AND any backwards move; the handler reports 'cannot extend' instead of silently notifying. Regressions: pure boundaries (day-1, overdue, missing, never-shortens sweep -30..63), real-row proof of exactly +7d once with a refused second call leaving the row unchanged, overdue/NULL establishing a week, and source pins against inline duplication and against dropping the SQL guard. Verified the guard string is present in the deployed binary. Historical note: 7c3eebaf is already released — that early release is not reversible; no shipped order is currently affected.

- U-59 (2026-12-12): live-stack HTTP regression for the U-58 money rule, wired into the single-source smoke gate. Self-fixtures a shipped order with 30 days remaining, logs in as the vet buyer, submits the extend form through real friction (vetlib solve_captcha), and asserts the deadline moved by EXACTLY +7 days with extended=true; a second direct POST is refused 400 by the extended guard and leaves the row byte-identical (asserted by DB state, since requireFriction's grant makes status meaningless for the second call). Fixtures cleaned in a finally block. Mutation-proven: deleting extendDeadline's next-branch (reverting to now+7) makes the smoke gate FAIL, and restoring it makes smoke pass again. Scope limit recorded honestly: this replays only where the untracked dev fixtures exist (.env CAPTCHA_TEXT_ALT=1 and vet/roles.json); CI lacks them, so the gate announces an explicit SKIP there rather than breaking or passing silently. A CI-permanent Go httptest version (reusing postForm/newTestSessions) remains a follow-up.

- U-61 (2026-12-12): the migration chain could not build an EMPTY database. 0028_site_flags had been archived to docs/archive while 0029 still ran INSERT INTO site_settings SELECT ... FROM site_flags, so every from-scratch replay aborted at 0029 — fresh installs (install.sh) and CI's fresh-volume smoke use the same sorted *.up.sql glob. Invisible on the dev stack because smoke applies migrations only when public.users is absent. Repaired by restoring the creator with git mv, leaving 0029 byte-identical (applied history stays immutable; guarding 0029 with to_regclass would have rewritten it). Permanent guard in the single-source smoke gate: replay every migration into a throwaway database, require the six core tables and that site_flags is consolidated away, then drop it. Mutation-proven: re-archiving 0028 makes the gate FAIL; restoring makes it pass. Report-only: the live schema_migrations ledger stops at 31 while files run to 41, so install.sh would re-run 0032-0041 against this database.

- U-60 (2026-12-12): CI-permanent HTTP regression for the U-58 money rule (TestFixme4U60ExtendHTTPAddsSevenDays). Self-fixturing: creates its own customer, approved vendor and shipped orders, so it runs on a migrations-only database and cannot go green by finding no fixtures. Boots the real router with Deps{Pool} and NewPGAuthStore (a nil store makes RegisterAuthRoutesFull log-and-skip and leave captcha unset), seeds the session via sm.LoadAndSave + userIDKey/roleKey/createdKey and replays the cookie, then drives the extend form through postForm (prompt read from app.captcha.Challenge server-side, never scraped prose). Asserts exactly +7 days, extended=true, a second submission leaving the row byte-identical (state, not status — the friction grant makes status meaningless), and an overdue order still buying a week. Proven on an EMPTY database; mutation-proven (deleting extendDeadline's next-branch fails it, restoring passes). Fixture SQL lesson: ($3 || ' days')::interval makes Postgres infer the parameter as text, so pgx cannot encode an int — use make_interval(days => $3::int). Blocked until U-61 repaired the replay. CI's go job still has no DATABASE_URL, so this skips there until the DB-service batch lands.

- U-62 (2026-12-12, part 1): removed a vacuous money assertion and made four tests self-fixturing. TestMoneyUnbalancedAndAppendOnly targeted (SELECT id FROM ledger_entries LIMIT 1), which is NULL on an empty table: zero rows matched, UPDATE returned no error, and the test reported 'append-only enforced' without attempting a mutation — it only passed on the populated clone. It now seeds a real balanced pair inside a transaction, targets that row by id, requires the UPDATE and the DELETE to fail, verifies the memo is unchanged, and rolls back (savepoints continue past the expected errors), leaving no rows. Added u62Party (buyer + approved vendor owned by a DIFFERENT user) so tests stop borrowing FK values from rehearsal rows and never create a self-trade — threads_check requires participant_a < participant_b, which a self-trade violates and which is what made U-55 fail. Converted U-50 dashboard deltas, U-58 row proof, U-55 settle and U-33 withdrawal invariant to own fixtures; U-33 creates its own vendor_<uuid> account. Fixed a real leak in U-60: defer pool.Close() ran BEFORE t.Cleanup fixtures, so every cleanup Exec hit a closed pool and silently no-ops; t.Cleanup(pool.Close) registered first runs last. Inherent residue documented: tests posting COMMITTED legs cannot delete them (append-only forbids DELETE too), so those rows and the order/party rows they reference persist by design. All six proven on a migrations-only clone.

- U-62 part 2 (2026-12-12): CI now ENFORCES the DB-backed money regressions. The go job had no database, so every money test took its t.Skip branch — green while enforcing nothing. Added a Postgres service named money_test (moneyPool refuses to mutate any other name; a differently-named CI database would have skipped ~20 tests silently), a schema-load step that asserts the schema is non-empty, and DATABASE_URL. Converted the remaining fixture-dependent tests: cloneOrder now builds its own source order (own parties, product, line item) instead of t.Skipf, so the five idempotency/stock/withdrawal money tests actually run; the behavior tests create their own vendor via u62Party, their own vendor_<uuid> ledger account (migrations seed only escrow/platform_fee/refund), and their order fixture now supplies the NOT NULL checkout_ref it was missing; their t.Skipf fixture failures became t.Fatalf so a broken fixture cannot masquerade as a pass. Proven per-test on migrations-only clones, then by emulating CI exactly (fresh money_test + migrations + go test ./... -count=1).

- U-63 (2026-12-13): root cause of five weeks of dead CI. ci.yml line 138 was '- name: Smoke gate (single source: scripts/smoke.sh)' — an unquoted YAML plain scalar containing ': ', parsed as a nested mapping, so GitHub rejected the entire file ('Invalid workflow file ... line 138') and created zero jobs. Introduced with the U-40 smoke step; last successful run 2026-11-04 (run 94); runs 581-585 all conclusion=failure, zero duration/jobs/check-runs. My inference of an account/billing block was WRONG: the run-page annotation names the YAML error, and annotations are not check runs. Fixed by quoting the name; the workflow is now parsed by a real YAML parser BEFORE publishing, using the cached module offline (throwaway module in ~/.gotmp, GOPROXY=file://GOMODCACHE/cache/download) so the repo's go.mod/go.sum stay untouched — an earlier in-repo 'go run' of a go.sum-only import had mutated them and was reverted. FINDING for the next batch: CI's generated .env omits ONION_HOST, so smoke.sh's SAN assertion 'grep -q "DNS:$ONION_HOST"' degrades to 'grep -q "DNS:"' and passes for any certificate — a CI-only vacuous proof.

- U-64 (2026-12-13): CI plumbing repaired so the money regressions actually RUN. (1) smoke.sh probed postgres with `compose exec` BEFORE `compose up`, which only works when a stack is already running — on a fresh CI runner it died in 3s with 'service postgres is not running' then 'SMOKE FAIL: migration 0001'. Now postgres is started and pg_isready-polled before the migration probe; the app still boots only after migrations. (2) CI generated ONION_HOST for the certificate but never wrote it to .env, so smoke's SAN assertion degraded to `grep -q "DNS:"` and passed for ANY certificate — a CI-only vacuous proof. CI now records ONION_HOST in .env AND smoke fails loudly if it is empty; the guard is proven in both directions by running the real extracted lines against fixture .env files. (3) golangci-lint ran BEFORE the test step, so ~30 style findings suppressed the schema load and the entire DB-backed suite (both skipped). purge+lint now run AFTER test: a style tool can never again hide money-path results. (4) CI's generated compose config had a blank wallet-rpc password; set explicitly. Remaining, deliberately not swept here: the lint findings themselves (errcheck/unused/gosimple/ineffassign, mostly pre-existing since 2026-11-04; two are mine in money_invariants_behavior_test.go) and govulncheck's informational stdlib findings. The full finding list is printed by the gate as evidence for that batch.

- U-65 (2026-12-13): CI's first real test run exposed a Go test that drives the LIVE stack — TestPGPSecondFactorEnforced shells out to vetlib, which needs the untracked vet/roles.json fixture and a running market; in CI it died with FileNotFoundError. Live-harness tests now announce an explicit SKIP when that fixture is absent, and fail loudly instead when ONIONSHOP_REQUIRE_LIVE_VET=1 (the dev gate sets it, so the check is still enforced where the stack exists). Proven in both directions: enforced+fixture=PASS, fixture removed=SKIP, fixture restored byte-identical (sha256 verified). Also corrected a U-64 mistake: moving lint after test meant a red test SKIPPED lint, trading one suppression for another — purge+lint now carry if: always(), so test and lint results are both visible on every run. CI status after this batch: smoke GREEN (first time since 2026-11-04, including the U-61 migration replay), sqlc GREEN, test expected GREEN, lint still RED with 76 pre-existing findings (68 errcheck / 6 unused / 1 gosimple / 1 ineffassign) — that cleanup is its own batch, not swept here.

- U-66 (2026-12-13): all 76 lint findings resolved in code, not by muting checks. 68 errcheck sites made explicit and 36 return-arity/import corrections driven by the compiler. Method lessons, each from an aborted attempt that was verified and reverted or gated: never patch from GitHub CI log line numbers (run the pinned golangci-lint v1.64.8 LOCALLY so numbers match the tree); errcheck reports the column of the call's LPAREN so the selector starts at col-1-len(call), asserted per site, which is what makes one-line closures like t.Cleanup(func(){ p.Exec(...) }) patchable; the compiler phrases arity errors two ways and go vet PREFIXES them with 'vet: ' while go build does not; the blank list is '_,' x (n-1) then '_ =' (a variant produced '_, _, = ' and a syntax error, now grep-guarded); go build does not type-check _test.go so test sites surface only via vet, one at a time; multi-line deletions in one file must apply descending; function-name extraction must skip the receiver ('(\w+)\s*\(' grabbed the word 'func' from 'func (a *App) handleWallet(' and made every caller scan match everything); struct-field parsing must be indent-aware because line is a function-local type — a column-0 brace regex swallowed the whole handler, and the S1016 equality guard correctly refused the conversion. Deleted four provably superseded functions after zero-caller scans over internal/, cmd/ and templates: handleWallet (-> handleWalletPage, which is what /wallet routes to), rotateToFreshToken (-> sm.RenewToken at login step 1 + recordPendingToken), decodeImageSized (-> decodeImageSizedSeekable; its only two references were comments), paginationData (no callers). maintenance.go's ineffassign was a dead first read of maintenanceCurrent() overwritten right after maintenanceLoad. S1016 applied only after asserting line and stockLine have identical field lists. RETRACTION: the earlier 'Leaderboard double-close panic' was inferred from a doc comment promising Stop; no Stop method exists, so there was no panic — the vestigial mu/closed fields were removed and the comment now states context cancellation is the only stop path. Final local lint: zero findings.

- U-67 (2026-12-13): a FRESH INSTALL COULD NOT AUTHENTICATE. users.totp_secret / totp_enabled / backup_codes and the whole site_stats table existed only in the long-lived dev database; the migration chain never created them. Proven, not inferred: running the real qAuthUserByUsername on a migrations-only database failed with 'column "totp_secret" does not exist' while the same query succeeded on live. No test drove PGAuthStore against a fresh chain, so CI never saw it. Repaired with NEW migration 0042 (applied history immutable), definitions copied from live introspection and every statement guarded; added TestFixme4U67FreshChainSupportsAuthAndStats which drives the real store plus site_stats writes and the metric CHECK, mutation-proven by building the chain WITHOUT 0042 (must fail) and with it (must pass). Ledger drift resolved truthfully: all ten pending files (0032-0041) replay cleanly on a live clone, and live contains every object the chain defines (zero missing across tables/columns/constraints/indexes/triggers/functions), so versions 32-42 were recorded rather than re-run. Root cause of the drift: smoke.sh applied migrations WITHOUT recording schema_migrations (install.sh does record), so any smoke-built database had an empty ledger; smoke now records each applied version and asserts max(version) equals the newest file, which also stops silent recurrence.

- U-68 (2026-12-13): builder toolchain bumped to remediate the 18 stdlib advisories. Every advisory's 'Fixed in' was go1.26.9-12 and NONE was fixed in 1.25.x, so a bump was the only real remediation. Registry-resolved golang:1.26-alpine -> go1.26.12 at sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd (digest re-verified before encoding; never tag-only). The CI vuln job moved to the SAME minor, because scanning a newer Go than the builder would report green over a still-vulnerable artifact; smoke now asserts builder-minor == vuln-job-minor, proven in both directions on mutated copies. Verified the SHIPPED binary embeds go1.26 (grep of the deployed artifact), not merely that the builder image says so. The go job stays pinned at 1.25.x and go.mod stays 'go 1.25.0': golangci-lint v1.64.8 cannot parse newer export data, and raising the module's go directive would make the 1.25 lint job refuse to build. continue-on-error remains true for exactly one run — it flips to blocking only after a clean 1.26 scan is observed in CI (this host cannot reach proxy.golang.org or the vuln DB; an earlier local govulncheck 'failure' was a 403 module fetch, not a code incompatibility, and was discarded).

- U-69 (2026-12-13): the U-68 bump was right but the scan still failed, and the cause was a weakness in my own guard. setup-go resolved the floating 'go-version: 1.26.x' to go1.26.11 while the digest-pinned builder image carried go1.26.12, so govulncheck reported five advisories (GO-2026-7052/7051/7049/7039/7037) that the shipped binary had already fixed. The U-68 parity guard compared MINORS only, so 1.26 == 1.26 passed while the patches differed. Also note the run's overall conclusion was 'success' purely because continue-on-error masks the vuln job — the step itself failed, which is why the step, not the run, is the signal. Repaired by pinning the vuln job to the EXACT patch 1.26.12 and replacing the guard with a full-version comparison against the Go version embedded in the SHIPPED BINARY (read out of the deployed artifact, not inferred from an image tag); floating .x pins are now rejected outright. Guard proven on four cases with the real extracted lines: older patch fails, floating pin fails, unreadable binary fails, exact match passes. The scan also reports 3 imported-package and 20 required-module advisories that our code does not call; those do not fail govulncheck. continue-on-error stays true until a clean scan is observed in CI, then it flips to blocking.

- U-70 (2026-12-13): govulncheck is now a BLOCKING gate. The clean scan was observed first (run 49084152572, govulncheck step success under the exact go1.26.12 pin), and only then did continue-on-error flip to false — the batch even re-reads that recorded step conclusion as a precondition and refuses to flip without it. The stale header comment that promised informational status 'until the runtime base image is bumped' and cited a 1.23.12 lint pin was rewritten to describe reality: builder and scanner pinned to the same exact patch, go job deliberately still 1.25.x for golangci-lint v1.64.8 export-data compatibility. Added a permanent smoke guard that the vuln job is not informational, proven on three cases with the real extracted lines (true fails, false passes, absent passes since false is the default). Consequence accepted deliberately: a future advisory now reddens CI, and the parity guard forces builder and scanner to be bumped together rather than letting the scan drift ahead of or behind the shipped artifact.

- U-71 (2026-12-13): closed the toolchain-parity gap — the go job tested Go 1.25 while the shipped binary was built with Go 1.26. Root constraint was golangci-lint v1.64.8 being unable to parse Go 1.26 export data, so this required a linter upgrade, not a pin bump. Resolved v2.16.0 from upstream (module github.com/golangci/golangci-lint/v2, requires go 1.26.0 — hence it must be BUILT with 1.26, which is the point). Migrated .golangci.yml to the v2 schema: version 2, linters.default: none replacing disable-all, gosimple folded into staticcheck, exclusions replacing exclude-use-default, run.timeout dropped because v2 ignores it (the CI step passes --timeout). Coverage deliberately HELD at the v1.64 contract via staticcheck.checks: [SA*, S1*]; v2 additionally enables ST*/QF* by default, which were never enabled here. go job pinned to exact 1.26.12 with the assertion and the now-false v1.64.8 prose corrected; smoke now asserts THREE-way parity (go job == vuln job == Go embedded in the shipped binary), proven on four mutated cases. Non-vacuity proven with a temporary probe package: errcheck, govet, ineffassign, staticcheck (SA1019 and an S1xxx both required) and unused each had to fire, so a migrated config that silently enabled nothing could not read clean; probe deleted and the real tree lints to zero. go.mod stays 'go 1.25.0' on purpose: the host is go1.25.12 and proxy.golang.org toolchain downloads return 403 here, so raising the directive would break every local gate. CONSEQUENCE: local lint now runs inside the digest-pinned builder (docker run ... golang:1.26-alpine@sha256:d8fb4fff... with GOPROXY=https://goproxy.io,direct), because a linter requiring Go 1.26 cannot be built by the host toolchain. DEFERRED, measured not hidden: enabling ST*/QF* yields 10 findings — QF1001 (De Morgan) at cmd/onionshop-thumbs/main.go:29, admin_handlers.go:427, auth_handlers.go:40 (username charset validator), canary.go:182, fixme4_alert_once_test.go:74, fixme4_canary_mount_test.go:29; QF1003 (tagged switch) at checkout_handlers.go:130, exchange_rates.go:88; ST1005 (error-string punctuation) at admin_handlers.go:424 and :428, which are USER-FACING validation copy, so fixing them changes UI text. That is a coverage decision for its own batch.

- U-73 (2026-12-13): U-71's CI run went red at 'Assert toolchain integrity' and SKIPPED the test step, so that run enforced no money regressions (lint still reported because of if: always()). Cause was my own f-string: the pattern was built as 'go1' plus the full semver, producing go1\.1\.26\.12, which matches nothing — CI rejected its own correctly installed go1.26.12. Local gates never execute that step and the U-71 parity guard compared only the PINS, so it passed while CI's own gate was broken: the third 'local green, CI red' of this session from something local gates do not run. Repaired by deleting the regex in favour of an exact comparison, [ "$(go env GOVERSION)" != "go1.26.12" ], derived from the job's own pin. Added a smoke guard that the assertion literal equals the pin, so a future bump that forgets the assertion fails locally AND in CI. Both proofs use the REAL extracted lines: the assertion logic against a stubbed go binary (exact pin passes; older patch, old minor and the substring trap go1.26.120 all fail), and the drift guard against the literal that actually shipped (go1.1.26.12 fails, stale minor fails, agreement passes). METHOD DEFECT recorded: the first gate run piped smoke through 'tail -6', which discarded the SMOKE FAIL line and kept only the failure handler's nginx dump, so that transient failure is UNDIAGNOSED — not claimed as flakiness. Gates now capture smoke's full output to ~/.gotmp and print the failure line with context; the exact sequence (live-vet tests -> container lint -> smoke) was re-run and passed.

- U-72 (2026-12-13): the DEVELOPMENT HOST toolchain was the last parity gap — go1.25.12 locally while the shipped binary is go1.26.12. CI covers the shipped toolchain after U-71/U-73, so this was about local-gate parity and restoring NATIVE lint: golangci-lint v2.16.0 requires Go >= 1.26 to build, which is why U-71 ran lint inside the builder container. Upgraded via GOTOOLCHAIN=go1.26.12 fetched with GOPROXY=https://goproxy.io,direct (proxy.golang.org returns 403 on this host; the Dockerfile already uses this mirror). GOPROXY persisted to the same mirror because native lint needs module downloads. No system install, no PATH surgery: settings live in go env (user-level); revert with 'go env -u GOTOOLCHAIN GOPROXY' (previous: GOTOOLCHAIN=local, GOPROXY=https://proxy.golang.org,direct). Every gate proven UNDER the candidate BEFORE persisting: build, vet, full suite on a fresh money_test clone with ONIONSHOP_REQUIRE_LIVE_VET=1, native lint invoked exactly as ci.yml invokes it (twice — once under inline env, once under persisted settings with no env), and smoke with full-log capture. go.mod deliberately stays 'go 1.25.0' — a language directive, not a toolchain pin; raising it would force toolchain downloads on every older host. Deliberately NOT done: no host-Go assertion in scripts/smoke.sh — CI's smoke job has no setup-go step, so host parity cannot be checked there. Ordering honoured: U-71's v2 pin landed first; v1.64.8 could not build under 1.26. All four toolchains now agree: host, CI go job, CI vuln job, and the shipped binary all on go1.26.12.

- U-74 (2026-12-13): the deferred coverage decision executed — staticcheck now runs the pinned v2.16.0 DEFAULT checks (SA*+S1*+ST*+QF* minus upstream's doc/naming exclusions), exactly the measured scope; naively adding ST* would also enable those and exceed it. All 10 findings fixed in code, none muted. Six De Morgan rewrites proven equivalent BEFORE patching: both charset validators (username, slug) by exhaustive comparison over every rune 0..0x10FFFF; canary pause-clearing, alert-ordering and mount assertions by truth tables; thumbs suffix gate over a 20k-string corpus. Two QF1003 chains (checkout action remove/update, FX currency EUR/AUD) converted to tagged switches with case bodies verbatim. ST1005 needed TWO passes: removing the trailing periods was not enough (it then demanded lowercase initials), and both errors are displayed verbatim to admins via fail(err.Error()) at admin_handlers.go:247 and :497 — so the period removal had actually CHANGED the UI. Final resolution separates concerns: validateCategorySlug returns lowercase Go-convention sentinels (errSlugLength/errSlugCharset) and categorySlugError maps them back to the sentence-case UI copy, restored byte-for-byte from git HEAD (verified against HEAD, not memory), with unknown errors passing through verbatim. Net user-visible change versus pre-U-74: NONE. TestFixme4U74SlugValidationCopyPreserved pins sentinel identity, wrapped-error mapping, verbatim passthrough, the sentinels' own ST1005 cleanliness, both mapped call sites, and the exact copy — mutation-proven by deleting the period (test must FAIL) and restoring byte-identically (sha256 verified). HOST INCIDENT en route: the first measurement reported '0 findings' because every lint invocation failed with 'requires go >= 1.26.0 (running go 1.25.12; GOTOOLCHAIN=local)' — ~/.profile exported GOTOOLCHAIN=local (the historical 403 workaround), overriding the go env file U-72 persisted; U-72 had verified inside the script, which unset the inherited var, not in a fresh shell. The export is commented (backup ~/.profile.u74bak), the note corrected, and parity proven in login/interactive/direct shells with the inherited export stripped. A stale GOTOOLCHAIN=local also remains in the systemd user environment; harmless for terminals (profile no longer re-exports) but worth clearing with systemctl --user unset-environment GOTOOLCHAIN. Batches now preflight host==shipped and print the lint log on execution failure instead of conflating it with a vacuous enable.

- U-75 (2026-12-13): the last floating pin closed — govulncheck was installed @latest, the same drift class as the floating go-version that made U-68's scan analyse go1.26.11 while the image shipped go1.26.12. Pinned to v1.11.0, resolved from the module proxy with 'go list -m -json golang.org/x/vuln@latest' (what @latest actually resolves to, not a guessed tag; requires go 1.26.0, checked against the host toolchain before adoption). The installed binary's embedded module version was verified with 'go version -m' — proof the pin is what RUNS, not merely what the YAML says. The vulnerability DATABASE stays live on purpose: freezing it would hide new advisories, so only the TOOL is pinned. A smoke guard rejects any non-semver scanner pin, proven on mutated copies (latest, master, partial version fail; the exact pin passes). LOCAL SCAN UNAVAILABLE, measured not assumed: govulncheck fails here with 'HTTP GET https://vuln.go.dev/index/modules.json.gz returned unexpected status: 403 Forbidden' — an egress limit on this host, NOT a pin defect; CI has the network and is the oracle, and the CI log is checked for the pinned install line. TWO SELF-INFLICTED DEFECTS found and fixed en route: (a) the inserted comment's FIRST line lost its 10-space indent, breaking the run block scalar — the real YAML parser caught it BEFORE publishing, which is exactly the U-63 lesson (an unvalidated workflow once cost five weeks of dead CI); (b) the follow-up pin check searched the whole run block for the substring '@latest' and matched the explanatory PROSE 'never @latest', reporting a floating pin that did not exist. The check is now comment-aware: it asserts on the actual 'go install' command line, requires exact semver, and is proven to PASS with the prose present and to FAIL on @latest/@master/partial/missing/duplicated install lines. Trade-off recorded: a pinned scanner can go stale against a future Go bump, but the job is BLOCKING so incompatibility fails loudly rather than under-reporting; re-validate the pin whenever Go is bumped. New advisories can still turn the job red without a code change — the gate working.

- U-76 (2026-12-13): item 4. The U-73 smoke transient could not be retro-diagnosed — the invocation piped smoke through 'tail -6', which discarded the SMOKE FAIL line and kept only fail()'s nginx dump; no log file was written and the app container has since been recreated, so its logs from that window are gone. Surviving nginx/redis logs DO narrow it: nginx probes at 11:20:59, redis restart at 11:21:05 — a ~6s window that fits only the redis-down assertion (wait_app polls 180s, wait_health 90s, the fx-feed poll 90s; all would fail minutes later). The earlier fx-feed-race guess is RETRACTED. Structural deliverable: smoke.sh now captures its OWN full run to ~/.gotmp/smoke-<UTC>.log and emits the reason as the LAST line (reason + rc + log path), so evidence no longer depends on the caller's discipline — `smoke.sh | tail -1` still yields the diagnosis. The patch CHAINS with the pre-existing EXIT trap (capture rc, run 'C start postgres redis', then report); clobbering it would have left the stack stopped after every failure, and the guard aborted the first attempt for exactly that reason. Proven on the real header and real trap against stub bodies: success captures without noise; failure preserves rc=7, runs cleanup, and puts the reason last; the ORIGINAL `| tail -1` defect case still surfaces the reason; command substitution fires no spurious report (BASHPID guard); a set -e abort both reports and cleans up. RACE NOT DEMONSTRATED in 3 trials, so the fixed sleep is LEFT UNCHANGED and the timing explanation stays a labelled hypothesis. No speculative patch. Two consecutive gate smoke runs green; that is not proof of absence for a rare transient.

- U-77 (2026-12-14): the redis-down probe now takes ONE request and reports the OBSERVED values. mktemp + curl -D writes headers to a file while -w '%{http_code}' returns the status, so both assertions read the same response; failure messages became 'status=<code>' and 'header=<value|absent>', which distinguishes a DB-side 503, a genuinely-live redis, and a nil RDB — three mechanisms the old 'redis component not down' message could not tell apart. Case-insensitivity of the old grep -qi is preserved by lowercasing the extracted value. sleep 3 is UNCHANGED: U-76 measured the flip at 0.29-0.32s against that 3s budget. RETRACTION: the earlier claim that atomicity 'eliminates' the non-atomic failure class was overstated — a DB-503-with-redis-ok fails the second assertion under both the old and new probe, so the verdict is unchanged in that scenario; the real gains are a single consistent snapshot and actionable diagnostics. TWO SELF-INFLICTED DEFECTS in the first attempt, both caught by the proof gate before publishing: (a) the awk assumed curl's -w status code appears FIRST, but it is appended LAST, so the code variable stayed unset and 'read -r code hdrs' consumed the header value (observed as 'status=down'); (b) the fake curl in the proof harness never emitted the trailing status code at all, so three of its four 'PASS' results passed for the wrong reason — the harness was not a faithful stand-in. The replacement proof uses a fake curl that honours -D/-o/-w exactly and covers six cases including a missing header and an uppercase value. Stress: 15 real redis-down cycles driven through the extracted production fragment, all green; not proof of absence. The U-73 transient remains UNDIAGNOSED, with U-76's full-log capture plus these observed values as the diagnostic path if it recurs.

- U-79 (2026-12-14): item 3 scoped by MEASUREMENT, not assumption. A clean git-archive tree (tracked files only — no vet fixture, no .env) against a migrations-only money_test with CI's env gave 229 PASS / 2 SKIP / 0 FAIL, so the skip surface is exactly TestCheckXMRAddressAgainstDaemon and TestPGPSecondFactorEnforced — not the 71 t.Skip sites a grep suggests (the rest are guards that do not fire in CI). RETRACTIONS: (a) CheckXMRAddress is NOT pure base58 logic, it is a wallet-RPC validate_address call, so 'close it without a daemon' was wrong as stated; (b) the TestMoneyStockRestoreOnce vacuity hypothesis was wrong — cloneOrder self-fixtures parties/product/order/line-item on an empty clone (U-62), so its 'clone has no order items' branch is unreachable defensive code. An earlier 'CI-equivalent' run reported 32 failures that were MY harness's fault: CI loads migrations only, but I also loaded db/schema.sql, then swallowed the resulting conflicts with '|| true', and the host's untracked vet/roles.json made the live PGP test run instead of skip. Two CI-permanent tests added, no new CI infrastructure: TestU79PasswordOnlyCannotAuthenticate drives the real router via fakeAuthStore with a PGP-enabled account and asserts the password-only POST redirects to /login/2fa AND records ZERO login-history writes (the gate at auth_handlers.go:941 returns before userIDKey and AuthRecordLogin), with a no-factor control that must reach /account and record exactly one write — the control is what makes the bypass assertions non-vacuous. TestU79WalletClientNettypeAndFailClosed drives our wallet CLIENT against an httptest fake (walletPost and daemonURL read their endpoints from the env at call time; walletTransport is nil without a user, so no digest emulation): nettype parsing, observable mainnet-on-stagenet mismatch, and FAIL CLOSED on both an RPC error object and a non-200 status. Both mutation-proven on production code (gate forced off; r.Error check forced off), each restored sha256-identically. Verified under CI conditions in a clean archive: both new tests RUN and PASS, the two live-harness tests remain explicit SKIPs. Still dev-only and labelled: the daemon's own address validation and the harness actually solving a PGP challenge — monerod sits behind the rehearsal compose profile, and faking those would test the fake rather than the product.

- U-81 (2026-12-14): secret-handling audit and the first hardening pass. DISCLOSURE: the audit script's own argument masker leaked two credentials into the operator transcript — the Redis requirepass and the wallet-rpc --rpc-login pair. Cause: it masked the FLAG (--rpc-login=<redacted>) while both passwords are separate positional array elements after their flags, so masking the flag gave false assurance. Both must be treated as disclosed and rotated; rotation is deferred to its own gated batch because recreating wallet-rpc can orphan its record of unconfirmed spends. AUDIT CORRECTIONS: the fx-feed Redis probe was invalid (ash has no /dev/tcp, so the failure was a shell limitation, not a network result) and Redis DOES require auth (NOAUTH confirmed); the sensitive-key classifier missed REDIS_URL, which embeds the redis password, so the earlier 'fx-feed holds zero critical secrets' was wrong as stated — the NETWORK segmentation claim still holds (fx-feed is not on internal_net and cannot reach wallet-rpc or postgres). AGE_PUBLIC_KEY and POSTGRES_PASSWORD were classifier false positives. Confirmed good posture: backups are age-encrypted with plaintext only on tmpfs; wallet-rpc has --rpc-login, no published ports, internal-only network; shipping addresses are ciphertext; mainnet enforces XMR_CONFIRMATIONS_REQUIRED >= 10. FIXED here: CRED 0664 -> 0600 (world-readable GitHub PAT) and eight group-writable executables 0775 -> 0755 (panic-wipe/backup/install/Onionshop/sync/gen-certs/pull_branch/smoke — several run as container PID1, so group-write was code execution); exec bit preserved so no git mode drift. sanitizedErr now also redacts XMR_WALLET_PASSWORD, REDIS_PASSWORD, OWNER, THEBACKUPOWNER and PANIC_SENTENCE — the identities are unrotatable, so one logged error would deanonymize the operator permanently. Proven red/green: the new test FAILS before the fix and passes after, one error PER KEY because sanitizedErr truncates at 300 chars and a single long error would silently drop later sentinels. OPEN, not patched: no withdrawal velocity cap or hot/cold split (app compromise is unbounded loss); wallet-rpc runs as root with a writable FS and --rpc-bind-ip 0.0.0.0 --confirm-external-bind; PANIC_SENTENCE resolves EMPTY (compose default) and the duplicate CAPTCHA_TEXT_ALT at .env lines 1 and 23 needs a decision; oniondev is in both docker and sudo, so user compromise is host root.

- U-85 (2026-12-14): the smoke gate could abort SILENTLY, and U-76's instrumentation could not report it. Cause: `grep -m1` (and `grep -q`) exit on first match, closing the pipe; the upstream writer takes SIGPIPE and exits 141, so `set -o pipefail` fails the pipeline and `set -e` kills the script WITHOUT calling fail(). Whether it fires depends on whether the writer finished first — nondeterministic. The U-84 run died exactly there: the log ends after the three-way parity echo, before the assertion-drift guard, with no SMOKE FAIL and no nginx dump. Ironically the U-76 fallback had the same defect: reason=$(grep 'SMOKE FAIL' log | tail -1) exits 1 on no-match, so set -e killed the trap handler before it could print 'reason not captured' — the fallback was unreachable in precisely its own case. Fixed: all four block extractions use grep | sed -n 1p inside { …; } || true (no early-exit reader; the existing emptiness guards still fire), the postgres refusal poll uses a case match on captured logs instead of `C logs | grep -q` (which could turn a MATCH into a false negative and fail 'app survived postgres loss'), and the report line is appended directly to the log as well as stdout so tee timing cannot lose it. Proven: SIGPIPE reproduced deterministically with a 20k-line producer (old form fails, new form succeeds, no-match still trips the emptiness guard); the assertion-drift guard still fails on go1.1.26.12 and go1.25.12 and passes on agreement; the report fallback now prints on a set -e death. SCOPING: this does NOT retro-explain the U-73 transient — that run emitted nginx logs, which only fail() produces, so fail() ran there; U-73 remains undiagnosed. Also measured: sessions ARE in Redis (136 sess:* keys, single ACL user 'default' with +@all ~*), so the earlier 'in-memory therefore no session forgery' retraction was itself wrong — fx-feed holds app's full Redis credential and can read/write session keys, which is an admin-takeover path from the external-input parser. Rotation did NOT fix that (same privilege, new secret); a dedicated ACL user (~fx:rates +set +get +@connection) is the fix and is the next batch. payer-wallet had been left on the OLD rpc credential by U-84's incomplete service list; recreated behind a gate on its own unconfirmed spends.

- U-89 (2026-12-14): landed the fx-feed Redis confinement. Sessions live in Redis (sess:*) and the store had a single ACL user, 'default' (+@all ~*), which fx-feed also used — so a bug in the Tor-side feed parser could read or forge an admin session. Rotating the password (U-84) did not fix that: same privilege, new secret. fx-feed now authenticates as 'fxfeed' with explicit commands only (-@all +auth +hello +ping +set +get +client|setinfo) and resetkeys ~fx:rates. Applied at runtime (no Redis restart, sessions preserved) and persisted in compose, because the store is non-persistent and a runtime ACL SETUSER would vanish. THREE REAL DEFECTS found by the proofs: (1) +@connection is a CATEGORY carrying client|list, client|kill, command, select and reset — ACL CAT confirmed it and CLIENT LIST initially SUCCEEDED, leaking internal addresses; (2) compose's string->argv parsing TRUNCATED the command at the unquoted '>', so the resolved argv ended at '--user fxfeed on' (25 tokens) — on the next restart that would have created fxfeed with no password and no rules and broken fx-feed entirely; quoting the password and subcommand tokens yields 36 complete tokens, verified token-by-token including the three --rename-command pairs and the empty --save value; (3) my own checkers were wrong twice — ACL DRYRUN returns a human-readable denial message, not the literal NOPERM that real execution prefixes, and real execution capitalises it ('NOPERM No permissions'), while redis-cli writes 'AUTH failed: WRONGPASS' to STDERR so a stdout-only capture read NOAUTH instead. The final throwaway proof is CAPABILITY-based with a positive control: correct password reads the sentinel, wrong password cannot, session GET and CLIENT LIST are denied, CLIENT KILL denied via DRYRUN (never executed). A real round-trip shows the confined client can read AND write its key (idempotent SET of the value just read, KEEPTTL, so the live quote is undisturbed). fx-feed recreated alone (--no-deps) and the feed age went numeric. A token-based smoke guard rejects default-user, missing ACL user, unconfined keys, category grants and whole-command +client — proven on six mutated copies, and form-agnostic so it holds for scalar or list commands. payer-wallet, left on the OLD rpc credential by U-84's incomplete service list, recreated behind a gate on its OWN unconfirmed spends with the credential recovered from its running container Args.

- U-95 (2026-12-14): item 3 resolved as Option A — the live-only tests stay in the dev gate and the SILENT SKIP is closed. The measured CI skip set was exactly two tests (229 PASS / 2 SKIP / 0 FAIL in a clean archive), not the 71 t.Skip sites a grep suggests. U-79 already made the wallet-client fail-closed logic and the 2FA-bypass invariant CI-permanent, so what CI cannot cover is the daemon's own validate_address verdict and the harness actually solving a PGP challenge; the gap closed here is VISIBILITY. recordLiveGate(t) writes a plain key=value marker (result/epoch/at/sha/dirty) under ~/.gotmp/livegate on PASS only — never on skip, never on failure — and smoke requires it fresh (default 24h; ONIONSHOP_LIVE_GATE_MAX_AGE_H overrides). Missing, non-pass, non-numeric, future or stale markers fail; the marker commit is printed and a non-ancestor sha is a NOTE, not a hard failure, so detached-worktree gates do not go falsely red. A recorder-drift guard counts recordLiveGate(t) call sites and runs in CI too, so a NEW live test cannot be added with a recorder and silently escape the gate. CI has no vet fixture and announces an explicit SKIP instead of pretending to enforce. MEASURED dev-gate coverage: passes here = TestPGPSecondFactorEnforced; does NOT run here = TestCheckXMRAddressAgainstDaemon. FINDING: TestCheckXMRAddressAgainstDaemon is uncovered EVERYWHERE, not just in CI — it skips on the dev host with 'dial tcp: lookup monerod on 10.152.152.10:53: no such host' because monerod publishes no ports and .env carries no XMR_DAEMON_URL. It is announced as a WARNING on every smoke run and is NOT protected by the freshness gate. Remedy offered, not applied: run it inside the internal network via the digest-pinned builder image sharing app's netns (docker run --network container:<app> -v repo:/src ... go test -run TestCheckXMRAddressAgainstDaemon), which would make it genuinely runnable and recordable. Proofs: recorder writes on PASS (real dev-gate run), nothing on SKIP (clean archive, no fixture, skip confirmed in the log), nothing on FAILURE (injected t.Fatal, test failed, source restored sha256-identically). Guard proven on the real extracted block against temp git repos with the real test files, nine cases: fresh passes; stale 25h, result=fail, future epoch, missing marker and an extra recorder call site all fail; the no-fixture CI path passes ONLY with the explicit SKIP announcement; the drift guard fires in CI too; the uncovered test is announced. SELF-INFLICTED DEFECT caught before publishing: LIVE_RUN/LIVE_SKIP were shell variables but not EXPORTED, so the generator read empty env and wrote 'for LT in ; do' — valid bash iterating ZERO times, so bash -n passed and the guard enforced nothing and announced nothing. The generator now refuses an empty list, the batch exports the measured sets, and a literal check rejects 'for LT in ;'. ENVIRONMENT NOTE: the first attempt's lint step died on DNS ('lookup goproxy.io ... server misbehaving'), not on a finding; lint is now run cache-first with GOPROXY=off and only falls back to the network with bounded retries, and an unrun lint gate aborts rather than publishing.

- U-97 (2026-12-14): root-caused a FALSE critical money alert that had been firing for five days. Measured: 49 critical rows in operator_alerts, all 'vendor obligations 4502975850000 exceed hot-wallet unlocked 0', earliest 2026-12-09 14:05:34 — predating every batch in this session. RETRACTION: an earlier probe reported 0 such rows because it queried message ILIKE '%INVARIANT%', but alertf adds the 'MONEY INVARIANT VIOLATED: ' prefix only to log.Print; the stored message has no such substring. The alerts were always persisted (queue_blind rows = 0). ROOT CAUSE: walletPost checked only res.StatusCode != 200, but monero-wallet-rpc answers HTTP 200 with a JSON-RPC error object ({"error":{"code":-13,"message":"No wallet file"}}). Decoding that into the caller's struct left UnlockedBalance at its zero value, so checkMoneyInvariants compared owed against a fabricated 0 and alerted. Proof by behaviour: the shortfall branch is only reachable when walletPost returns nil, and it fired 37 times in the app log while get_balance returned 'No wallet file'. The transport-error path was already correct (logs 'wallet balance unavailable (outcome unknown)' and returns) — the gap was the RPC-level error. FIXED at the root: walletPost now decodes into json.RawMessage, surfaces a JSON-RPC error as an error naming the method, message and code, and only then unmarshals into out. No new imports. isNoWalletErr still matches, so callRPC's self-heal retry is preserved (asserted). Red/green: the new test fails BEFORE the fix with 'unknown reported as zero' and passes after, with a positive control proving a well-formed success still decodes 4502975850000 — the fix is not 'error on everything'. U-79's fail-closed regression still passes. SECOND DEFECT, reported not fixed: checkMoneyInvariants calls walletPost directly rather than p.callRPC, so it never gets the isNoWalletErr self-heal that opens the wallet — which is why no auto-open lines appear. With the root fix, a closed wallet now yields an accurate 'outcome unknown' log instead of a false critical, but that means solvency is UNVERIFIED while the wallet is closed and only a log line says so; promoting that to a deduped operator alert, and routing the check through the self-heal path, are the offered follow-ups. The 49 historical rows are left intact as evidence — acking them is an operator decision. Note daemonPost has the same decode shape and was not changed.

- U-98 (2026-12-14): completed the solvency invariant. RETRACTION: doRPC does NOT share U-97's zero-on-error defect — it returns 'rpc error %d: %s' when rpcResp.Error != nil and bounds the body with io.LimitReader(1<<20), so SendTransaction/callRPC were already fail-closed; walletPost was the only gap. A self-healing balance method already existed (RPCProvider.GetBalance -> callRPC -> isNoWalletErr open-and-retry, errors wrapped 'get_balance: %w'), so the fix REUSES it rather than duplicating open/retry logic. StartIntegrityMonitor and checkMoneyInvariants now take an injected balance source, and StartBackgroundWorkers passes NewMoneroProvider().GetBalance — the SAME inline-provider idiom its sibling StartPaymentPoller and StartVendorFeePoller already use, so no new global and no second mechanism. A closed wallet is now opened and retried instead of leaving solvency permanently unverified. Classification extracted into solvencyOutcome(owed,bal,err) with three distinct outcomes ok/unverified/shortfall, so 'unknown' can never again be reported as a measured zero; unreadable-with-obligations raises a deduped alertOnce('high','money','solvency-unverified') (one row while unacked) instead of a false critical, and nothing is alerted when nothing is owed. The tick is 5 minutes; the ~10-16 min gaps between alert ROWS were alertf's 10-minute dedupe, so the earlier 100s observation covered ~10% of one tick and proved nothing — verification here waits a FULL 360s tick and aborts if any new shortfall row appears. Proofs: eight exhaustive solvencyOutcome cases including 'unreadable must not read as zero' and exact-cover; a source pin asserting the injected source, the classifier, the deduped alert, the ABSENCE of the bare walletPost read, and the wiring in auth_handlers.go; and a mutation deleting the err!=nil branch which must fail the test, restored sha256-identically. U-97, U-79 and the existing withdrawal-invariant test still pass. TWO derivation defects caught before editing: the caller search globbed only cmd/ (the real caller is internal/server/auth_handlers.go:1675) and the regex did not allow the 'go ' prefix; both aborted cleanly rather than patching the wrong site.

- U-100 (2026-12-14): removed the config trap where docker-compose.yml hardcoded XMR_WALLET_NAME=escrow2 while .env said onionshop and the code default said onionshop — three disagreeing layers, compose silently winning. compose now interpolates ${XMR_WALLET_NAME:-escrow2} and .env carries escrow2, so .env is the single source of truth with ZERO runtime change. Deliberately did NOT let the stale .env value take effect: the address files confirm onionshop IS the mining wallet (its address equals compose's --start-mining address), so pointing the payment scanner at it would break the deliberate mining/escrow separation and scan a huge coinbase history. CORRECTION carried forward: the earlier 'no real shortfall' evidence was measured against onionshop, the WRONG wallet; correct figures are escrow2 unlocked 10,350,999,000,000 piconero versus obligations 4,502,975,850,000 — headroom ~5.85 XMR (~2.3x), not ~463,000x. Also: opening a different wallet in monero-wallet-rpc DISPLACES the open one, so probes that opened onionshop plausibly closed escrow2. Wallet data NOT deleted — irreversible, unnecessary here, and escrow2 backs current obligations and every historical refund_tx. A smoke guard fails if the wallet name is hardcoded in compose, if the env line is missing, or if .env carries more than one XMR_WALLET_NAME line; proven on four mutated copies. Two probe defects fixed en route: --start-mining and its address share a line so grep -A1 returned --mining-threads, and the guard-proof regex omitted '.env' from the echo text. Also corrected a bad proxy: 'unpaid-but-addressed orders = 35' were cancelled rows with cancelled_at unset, NOT orders awaiting payment — the status cross-tab shows no payment-waiting state. Audit found exactly one compose literal shadowing a .env key (this one); no others.

- U-103 (2026-12-15): wallet-service hardening, with two corrections. RETRACTION (measured): both wallet services were ALREADY non-root — live id is uid=1000(monero) gid=1000(monero); the repeated 'runs as root' claim was an assumption substituted for an absent compose user: key. The root finding was real but MISATTRIBUTED: the backup container is uid=0(root) and remains open. SECOND CORRECTION: adding a tmpfs at /home/monero did NOT fix 'Failed to initialize ringdb: /home/monero/.shared-ringdb' — Docker mounts tmpfs ROOT-OWNED, so uid 1000 cannot create the ringdb directory and LMDB reports ENOENT rather than EACCES. Two forms were tested in throwaways with a FRESH EMPTY wallet (never real keys): tmpfs with explicit uid/gid/mode, and a named volume at $HOME which inherits the image's monero:1000 ownership. Chosen form: volume. Applied to BOTH wallet services: explicit user 1000:1000, read_only true, no-new-privileges true (previously false — the only two services with it disabled). ANSWER to 'is a writable FS inevitable?': no — the wallet dir is already a writable bind mount and only $HOME needs writes for ringdb and the log. Gated on a real get_transfers showing zero unconfirmed spends before recreating wallet-rpc; verified live id, ZERO ringdb errors after recreate, and a FULL 360s solvency tick where the app self-heals the closed wallet (U-98). VELOCITY design confirmed with the operator: gate VENDOR PAYOUTS ONLY. There are four SendTransaction sites (withdrawal_handlers.go:247, order_notifications.go:154, overpay_store.go:123,:251); refunds and dust sweeps stay automatic, so they remain an UNGATED drain path — stated, not hidden. Hold will be columns orthogonal to status (status stays 'approved') so reserved-balance queries and the two status-vocabulary pins are untouched; percentage and window live in site_settings following the volatility_* pattern; ACK is an admin-only, friction-gated, audited button on the existing /admin/withdrawals page.

- U-107..U-115 (2026-12-15): vendor-payout velocity hold with admin acknowledgement. Migration 0043 adds velocity_hold_at/acked_by/acked_at ORTHOGONAL to status, so withdrawals_status_check and the reserved-balance sums over ('requested','approved') are untouched and both vocabulary pins stay valid; seeds withdraw_velocity_pct=10 and withdraw_velocity_window_min=1440. velocityHeld is a pure classifier (float comparison deliberately: a threshold, not ledger math, avoids int64 overflow); zero/negative balance HOLDS, exactly-at-threshold does not. velocityHoldCheck runs BEFORE the serialised paid-claim so a held payout never enters claim/revert; unreadable balance HOLDS rather than treating unknown as zero; malformed settings fall back to 10%/1440; every fail-closed early return logs its reason. ACK is admin-only, single-shot and NEVER sends — Pay now still broadcasts via the unchanged claim path. PRIVILEGED-ACTION POLICY: CSRF (middleware) + explicit honeypot + AuditAppend, NO CAPTCHA, per TestPrivilegedHandlersDoNotRequireCaptcha; an earlier version wrongly copied the STAFF-facing ticket pattern's requireFriction and both handler and pin were corrected. Threshold/window editable on /admin/withdrawals. Admin visibility: held count on the withdrawals page, a dashboard tile, and a badge on the EXISTING finance hub-card — no new href, so hubPages and the strict len(got)==len(pages) coverage pin pass unchanged; dashboardCounts' pinned signature untouched. Added .alert/.alert-warning to shop.css because TestCSSClassContract requires every template class to be defined. MockProvider.GetBalance returns 0, so under XMR_MODE=mock every payout fails closed. SCOPE verified: refunds and overpay/dust NOT gated — refund destinations constrained (checkout sole writer of refund_address, validated), amounts bounded by the order; DecideOverpayRefund already has kill switch + AutoCap + DailyCap with overpayDailySpent at three sites. HONEST LIMIT: DB-write compromise can rewrite refund_address or set velocity_acked_at, so this bounds a malicious/compromised VENDOR and runaway automation, not full app/DB compromise. PROCESS DEFECT the U-67 smoke guard caught: every batch inserted schema_migrations rows into money_test only, never into the LIVE ledger that install.sh maintains, so smoke reported max=42 against newest file 0043. Fixed by verifying 0043's objects on live (3 columns, 2 settings keys) BEFORE recording version 43 with install.sh's exact INSERT ... ON CONFLICT DO NOTHING. Standing rule going forward: a batch that adds a migration must record it in the LIVE ledger too, not just the test clone. FIVE SELF-INFLICTED CODE DEFECTS also caught before publish: re.search without importing re; a strings.Index wiring pin that was VACUOUS ('false &&' kept the offset) replaced by an exact-literal pin; mutations run before DATABASE_URL export so the DB test SKIPPED and a mutation passed vacuously; the test App had no vendor store (set by RegisterCatalogRoutes, not newApp), which also exposed silent fail-closed returns; and a pin demanding friction on a privileged action. FOUR mutations each fail with the DB live and no skip: threshold maths disabled, guard short-circuited, hold decision forced off, CAPTCHA re-added to the privileged ACK (fails both the repo policy test and the corrected pin) — all restored sha256-identically. NEXT (U-108): daily loss budget 10 XMR/24h, admin-configurable, counting ALL outbound.

- U-116 (2026-12-15): fixed a real correctness defect in the U-107 velocity gate, found by reading the store rather than trusting the column name. ReviewWithdrawal sets status/reviewed_by/reviewed_at=now() but NEVER touches updated_at, and withdrawals has no trigger maintaining it (pg_trigger returned none) — so updated_at is CREATION time. The window sum keyed on updated_at therefore measured when a request was CREATED, not when it was PAID: an old request paid today fell outside the 24h window, undercounted spend and made the gate TOO PERMISSIVE. Extracted velocityWindowSpent(ctx,pool,windowMin) keying on reviewed_at, which the paid claim does set; a paid row with NULL reviewed_at has unknown payout time and COUNTS (fail closed). Behavioral proof: three fixtures all CREATED five days ago — paid-now 1000 counts, paid-3-days-ago 2000 excluded, NULL-reviewed_at 4000 counts — asserting a window delta of exactly 5000 against a measured baseline so other tests' paid rows cannot pollute it. A creation-time window yields 0; the mutation reverting to updated_at fails the test with the DB live and no skip, source restored sha256-identically. ENVIRONMENT: the first attempt died at link with 'no space left on device' (20G root, 19G used). Reclaimed 1.9GB of BuildKit cache and 6.9MB of old logs, then 'go clean -cache' freed 3.5GB — build cache only, module cache (1.7G) left intact so NO downloads were needed over the flaky proxy. Root cause of recurrence: repeated 'docker compose build app' accruing BuildKit cache; batches now end with a bounded 'docker builder prune --keep-storage 500m'. A resume also exposed a guard-design flaw: the batch's clean-tree gate rejected its OWN already-applied edits, so the resume asserts the dirty set is exactly this batch's two files with nothing staged. STILL NOT PROVEN: no HTTP-level test drives POST /admin/withdrawals/{id}/review on a held payout (hold-before-claim remains a source pin, not an exercised 409); the ACK handler's honeypot rejection, single-shot conflict, audit row and CSRF enforcement are unexercised; the settings handler's pct/window bounds are untested; no hold has occurred on the live stack. Session-injection pattern for those tests is known (app.sm.Put with userIDKey/roleKey per fixme4_extend_http_test.go).

- U-122/U-125 (2026-12-15): closed the HTTP-level coverage gap on the velocity feature. Three DB-backed tests drive the real router with an admin session and assert ROW STATE, not POST status. Harness: session seeded through app.sm.LoadAndSave (user_id / sess.role / sess.created) and the cookie replayed via newHTTPClient; the App is wired by in-package field assignment (auth/vendor/captcha/buildTemplates) plus RegisterWithdrawalRoutes, because RegisterAuthRoutes mounts those routes itself and a second registration panics chi. postForm is deliberately not used — it requires captcha fields, and privileged admin actions use CSRF + honeypot + audit, so a local postAdmin GETs the queue for a fresh csrf_token. FIRST ATTEMPT FAILED at GET /admin/withdrawals = 303 to /account/2fa/pgp: RequirePGP2FA gates admin/mod/vendor on the session flag pgp_2fa_ok that login sets after a solved challenge. Fixed by seeding that flag — the gate stays MOUNTED so the test walks the real path rather than a weakened router. DOC DEFECT found en route and corrected: pgp_2fa_gate.go's header claimed 'DEFINED but deliberately NOT mounted yet', while the gate is in fact mounted and enforcing; the header now states it is live. Coverage: a held payout keeps status='approved' with tx_hash NULL and velocity_hold_at set, returning 409; ACK returns 303, sets velocity_acked_at, writes an audit_log row, never sends, and a SECOND ack returns 409 without overwriting the timestamp; settings reject pct 0/101/abc and window 0/99999 with stored values unchanged, then accept 25/60. Three mutations each fail with the DB live and no skip: hold guard disabled, ACK single-shot clause removed, pct bounds removed — all restored sha256-identically.

- U-129 (2026-12-15): made the velocity-hold payout proof discriminating. U-122's hold-guard mutation had failed with 'velocity_hold_at was not set' rather than a status change, because the fixture amount exceeded the vendor's ledger balance of 0 — the N-04 availability re-check would refuse and revert the claim even with the hold disabled. So the test proved the hold RUNS, not that it PREVENTS A SEND. Two wrong turns first: assuming cloneOrder creates ledger accounts (it does not — the read showed no accounts/RecordLedgerTx reference), and a function splice that applied the +len('\n}\n') offset twice and ate three characters of the next function, caught by go build and restored from HEAD. Ground truth: RecordLedgerTx resolves accounts by name and errors if absent; callers ensure them explicitly (wallet_ledger.go:19 and the other ledger tests). Fixture now ensures the vendor account with INSERT ... ON CONFLICT (name) DO NOTHING, funds 2 XMR of balanced legs (vendor credit / escrow debit, no order reference), and sets the payout to 1.5 XMR so it is affordable. The batch REQUIRES the hold mutation to fail on the status assertion ('must never be claimed') and aborts if it is still caught only by the hold flag. Committed fixture legs leave residue in money_test, recreated every gate. Scope: proves the hold blocks an otherwise-successful payout under the mock provider, not a real Monero broadcast.

- U-133 (2026-12-15): operator-approved BACKFILL of the missing refund DISCHARGE legs. Measured: 6 of 9 refunded orders have refund_tx set (money actually left) and the refund account still carried their value as outstanding liability. The stale amount closed exactly: refund net credit 616,896,926,534 = 542,610,926,535 (order refunds already sent) + 74,285,999,999 (overpay payable unsettled). Backfilled 6 orders for 542610926535 piconero as balanced refund-debit / escrow-credit legs keyed refund-paid:<oid>:<dir>:<acct>, memo 'refund paid to buyer (backfill U-133)', only where status='refunded' AND refund_tx IS NOT NULL and no discharge existed. Verified by STATE: refund net 616896926534 -> 74285999999 (fell by exactly the discharged total), escrow rose by the same, 12 legs present, unbalanced_tx_refs=0, and a full replay inserted ZERO rows (61 -> 61). No orders rows touched; no UPDATE/DELETE against the append-only ledger. Audit trail is the explicit ledger memo plus this entry. RETRACTION: the earlier claim that refundOrder posts NO ledger legs was wrong — it posts via PostEscrowRefund (direct SQL), not RecordLedgerTx, so a grep for RecordLedgerTx was too narrow. The real gap is only the DISCHARGE. Forward fix belongs inside PostEscrowRefund because every call site is post-broadcast (the prior!='' branch, after a successful send, and settleRefundBroadcast after a confirmed wallet tx) — but adding refund-debit + escrow-credit there makes the four legs NET-NEUTRAL, and escrow is declared 'asset' while carrying a NEGATIVE net with refunds debiting it and payouts crediting it. That sign convention is an open design question, not something to settle silently. Two script defects en route: a display query repeated GROUP BY 1 over an aggregate, and the STATUS heredoc was unquoted so bash expanded the Python variables and the record step died with 'n: unbound variable' — the backfill had already landed but nothing was published. NOTE: this backfill silences no firing alert (checkMoneyInvariants sums vendor_% obligations and unledgered withdrawals, not the refund account); it makes the record truthful for the budget work. Budget consequence, measured: a ledger-based outflow query would have missed all 6 refunds, so U-108's daily loss budget should measure WALLET TRUTH (get_transfers out, amount+fee) rather than bookkeeping.

- U-137/U-139 (2026-12-15): forward fix for the stale refund liability, scoped by evidence. A gate requiring exactly 3 reviewed PostEscrowRefund sites ABORTED because there are 4: adminDisputeResolve (admin_dispute_handlers.go:211) has ZERO SendTransaction/refund_tx/provider references — it transitions state, posts the set-aside and commits with NO broadcast. So PostEscrowRefund is NOT universally post-broadcast and discharging inside it would mark unsent money as paid. Added PostRefundDischarge (refund debit + escrow credit, keys identical to the U-133 backfill so already-discharged orders are a no-op) and called it ONLY at the three confirmed post-broadcast sites: refundOrder's prior!='' branch, refundOrder after a successful send, and settleRefundBroadcast. The dispute path is untouched and a source pin fails if a discharge is added there or if that path starts broadcasting. The pre-existing 'refund:' leg is preserved because refundOrder's F-31 guard counts it to block a second send. Updated TestFixme4U55ReconcileSettleOnly from 2 legs/4242 to 4 legs/8484 — its intents (transition, balance, no duplication on a second settle) are unchanged, and it now also asserts exactly 2 discharge legs so the new expectation is not merely a bigger number. THREE mutations each fail with the DB live and no skip: reconcile discharge removed (the updated U-55 pin notices), discharge reduced to one leg, discharge added to the non-broadcasting dispute path. RETRACTION: the 3 orders with status='refunded' and refund_tx NULL are NOT unpaid buyers and NOT dispute resolutions (dispute=none) — all have paid_at NULL and ZERO ledger legs, created 2026-11-24, consistent with the unpaid-cancel path labelling them 'refunded'. Nothing was received, so nothing is owed; the residual issue is a misleading status label, not funds at risk. Confirming no payment ever arrived would need a wallet-side check.

- U-141..U-146 (2026-12-15): daily LOSS BUDGET of 10 XMR per rolling 24h, admin-configurable in XMR on /admin/withdrawals. Migration 0044 seeds withdraw_daily_budget_piconero=10000000000000, applied to live AND recorded in the live ledger (max=44) per the U-115 rule. DESIGN REVISED from the earlier wallet-truth plan: U-137's refund discharge made escrow credits a complete outflow record (payout, refund, overpay, reconciled), so outflowSpent is ONE ledger query windowed on ledger_entries.created_at rather than a new provider method. Refunds and dust are NOT held but CONSUME the budget — that is what makes it a budget rather than a second payout cap. budgetHold runs only when velocity passes, HOLDS on an unreadable outflow total, and alerts under distinct keys (withdraw-budget-hold / -unverified) so the operator can tell which rule fired. Malformed budget falls back to 10 XMR rather than disabling it. RESIDUAL: legs post AFTER the send, so a broadcast whose ledger write failed is invisible here (already raises RECONCILE MANUALLY); and this bounds vendor payouts, not full app/DB compromise. TEST CONSTRAINT: MockProvider.GetBalance returns 0 so velocity always fails closed under mock, making the budget branch unreachable over HTTP; budgetHold is proven against the DB directly and the delegation is source-pinned. FOUR SELF-INFLICTED DEFECTS caught before publish, all by reason-checking rather than exit codes: (1) deleting the created_at predicate left $1 unused so pgx failed with 'expected 0 arguments, got 1' — replaced with an always-true predicate that still consumes $1; (2) replacing the budget bounds with 'if false' left berr unused so the package failed to COMPILE — replaced with 'if false && (...)' so the invalid budget is genuinely accepted; (3) the window test used FIXED idempotency keys, making it one-shot against a given database (second run inserted nothing, delta 0) — keys are now unique per run; (4) making budget_xmr required broke TestU122VelocitySettingsBounds and would have made its invalid cases return 400 for the MISSING budget instead of the bounds under test — every post now carries a valid budget, two budget-specific invalid cases were added, and 12.5 XMR persistence is asserted. The mutation harness now exports fresh() so every mutation runs on a genuinely fresh clone, and rejects any failure caused by a build error, an arg-count error, or a skip. A 400s suite timeout was investigated and did NOT reproduce: the hung test was TestFrictionContractOnRenderedForms blocked in argon2, but the host was idle (6.5 GB available, load 0.13), params standard (t=3,m=64MiB,p=4), it does ONE login POST and passes alone in 1.23s — the ledger-lock and resource-starvation hypotheses were both wrong; it remains an unexplained one-off, not a claimed fix.

- U-150/U-153/U-156 (2026-12-15): fixed a REAL privilege hole found by asking whether to TLS postgres. VERDICT on TLS: skip. postgres publishes no ports, sits on internal_net (internal=true), every service has cap_drop=[ALL] and nginx's CapEff=0 (no NET_RAW), so no co-tenant can sniff the bridge and the traffic never leaves the host; a second cert lifecycle would add an expiry-outage mode for no gain. Revisit only if postgres moves hosts. THE HOLE: 0041's design authenticates as the bootstrap superuser and SET ROLEs to onionshop_app, but SET ROLE is governed by session_user, not current_user — 'if the session user is a superuser, any role can be selected'. Proven against the server: after the drop current_user=onionshop_app, then SET ROLE onionshop returned current_user=onionshop with rolsuper=true. So the drop contained accidents, NOT an adversary: any injected SQL could regain superuser and COPY ... TO PROGRAM. The existing U-38 test (fixme4_role_hardening_test.go) checks the DROPPED role's capabilities but never attempts to regain, which is why it stayed green. FIX: migration 0045 creates onionshop_run (LOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB NOBYPASSRLS), MEMBER of onionshop_app so all 144 grants and default privileges apply unchanged; the app alone switches to it. onionshop remains the admin principal for POSTGRES_USER bootstrap, install/migrations, smoke DDL and backup. Passwords are NEVER in a migration: install.sh and smoke set it from .env via STDIN so the credential never enters argv or the tee'd smoke log, and smoke reads .env EXPLICITLY because it does not source it (it relies on ${DB_USER:-onionshop} defaults) — a shell ${DB_APP_PASSWORD} there would have been empty and set a blank password. CI: smoke .env gains DB_APP_USER/DB_APP_PASSWORD, the go job sets the role password after the migration loop and exports ONIONSHOP_APP_DSN so the new guard RUNS instead of skipping. New guard internal/store/u150_role_test.go asserts the pooled role is onionshop_app, is not superuser, that SET ROLE onionshop is REFUSED, and that pg_execute_server_program is absent; removing the drop fails it on the role assertion. Verified live by pg_stat_activity: the app now connects as onionshop_run. Workflow YAML validated with a real parser before push. Runtime needs no DDL (grep found none), and no table or sequence lacks onionshop_app rights (0 and 0).

- U-160..U-164 (2026-12-15): built wallet-signer, an autonomy-preserving alternative to hot/cold sweeps. Cold sweeps were rejected on the operator's grounds: manual intervention leaves traces in several places (operator liveness cadence, workstation/chain timing correlation, consolidation-shaped outputs), trading a bounded financial loss for an unbounded deanonymisation risk. MEASURED MOTIVATION: the app holds XMR_WALLET_RPC_USER/PASSWORD and XMR_WALLET_PASSWORD, nc from the app container reports TCP_OPEN to monero-wallet-rpc:18083 AND payer-wallet:18084, and withdrawal_handlers.go calls NewMoneroProvider().SendTransaction directly — so app RCE drains the wallet with no DB tampering, making the app-level velocity hold and daily budget bypassable by construction. XMR_MODE=rpc on the live stack (an earlier 'mock returns 0' remark was true of tests only). DESIGN: a filtering reverse proxy in a separate trust domain holding the real credential. The app needs ZERO provider code change because doRPC uses SetBasicAuth — only env values move. Allowlist is exactly what the provider calls (get_address, get_transfers, get_balance, create_address) plus open_wallet with the FILENAME PINNED (callRPC self-heals via open_wallet, so a compromised app must not choose the wallet file); transfer is gated; sweep_*/transfer_split/relay_tx are denied; unknown methods DEFAULT-DENY. NO override path, so there is nothing to escalate through. Deliberately NOT a signer-side queue: an over-cap transfer is refused with a DEFINITE error, the app's existing claim-revert returns the withdrawal to 'approved', and an app-side cron will re-attempt — a signer-side queue would move money with no claim, no tx_hash and no ledger legs. CRITICAL CONTRACT: AmbiguousBroadcast matches on error SUBSTRINGS (timeout, deadline exceeded, eof, connection reset, broken pipe), so refusal messages must avoid all of them or a policy refusal would strand a claim at 'paid' with no transaction; genuine transport errors are passed through VERBATIM so the ambiguity latch still fires. Durable state is append-only JSONL with fsync BEFORE forwarding, no new dependency; intents count PESSIMISTICALLY (amount recorded on intent, 0 on outcome) so a crash makes the ceiling stricter, never looser. Six tests plus FOUR reason-checked mutations: ceiling disabled, default-allow unknown methods, intent amount not recorded, and refusal reworded to include 'timeout'. A VACUOUS ASSERTION was found and fixed: comparing spent before/after restart passes trivially when both are 0, so the test now asserts an ABSOLUTE 700. Two self-inflicted defects en route: WalletPass declared twice (RPC pass vs wallet-file pass), and a whitespace-exact multi-line anchor that failed because heredoc tabs became spaces in transit — renames are now line-wise and mutation anchors single-line. STILL INERT: nothing is wired; the app continues to reach the wallet directly. Wiring (compose wallet_net keeping the monerod path, credential split, and the app-side drain cron) is the next step, and without that cron a refused payout would wait for a human and defeat the autonomy goal.

- U-165..U-170 (2026-12-16): WIRED the signer, closing the app-compromise bypass. Resolved config verified (not the template): app XMR_WALLET_RPC_URL=wallet-signer:18085, app env has NO WALLET_RPC_PASSWORD, app networks=[internal_net], wallet networks=[wallet_net], signer=[internal_net,wallet_net], monerod joined wallet_net so wallet-rpc keeps its daemon. ISOLATION PROVEN AT L3, not just DNS: the first probe returned 'nc: bad address', which only shows Docker DNS does not resolve off-network names — an attacker with code execution would use an IP. Re-probed by address: wallet 172.22.0.3 is UNREACHABLE from the app (whose only interface is eth0 172.20.0.6/16) while the signer reaches it. POLICY PROVEN LIVE: the app calling sweep_all receives {code:-32001,'signer: method refused by policy'} and the request never reaches the wallet. The named volume inherited uid 1000 because the Dockerfile chowns /var/lib/signer (the U-103 trap); verified WRITABLE as uid=1000(app). TWO TRAPS AVOIDED: install.sh ensures XMR_WALLET_RPC_URL into .env, so changing only the compose default would have been INERT (same class as ONIONSHOP_DB_SSLMODE) — both were changed; and 'networks: [internal_net, edge_net]' appears on more than one service, so network edits are block-scoped. The wallet's own credential and monero-wallet-rpc argv are UNCHANGED, so the rehearsal harness is unaffected. INCIDENT: BusyBox wget does not support --user/--password and ECHOED the rejected option including the value, disclosing SIGNER_APP_PASSWORD to the terminal. Impact bounded (a capped signer token, not the wallet credential, usable only from internal_net) but rotated immediately; rotation proven by the OLD token being rejected and the NEW one authenticating, with the secret passed via STDIN and stderr suppressed so no failing tool can echo it. LESSON: never pass a secret as a CLI option to a tool that prints argv on error. STILL OUTSTANDING: the app-side drain cron (a signer-refused payout stays 'approved' and needs a re-review until it lands), and payer-wallet remains on internal_net because its rehearsal client is unidentified.

- U-171..U-175 (2026-12-16): FIXED AN OUTAGE I SHIPPED IN U-170. The signer used a plain Basic http.Client, but monero-wallet-rpc demands HTTP DIGEST (the wallet returns 401 to Basic), so every wallet read died: 'solvency UNVERIFIED ... get_balance: rpc error -32004: signer: upstream status 401'. get_transfers and create_address were equally broken, so payment detection and new payment addresses were down. The app's provider works because it pairs SetBasicAuth with walletTransport(), a digestTransport with MaxConnsPerHost=1 — monero nonces are bound to the TCP connection and the 401 body must be drained so the retry reuses it. I had recorded that property earlier and then failed to apply it. WHY THE GATES MISSED IT: /health exposes only X-Health-DB, X-Health-Redis, X-Health-Feed-Age — no wallet component — so smoke was blind, and I verified the read path only AFTER publishing. FIX: the digest transport is lifted VERBATIM into internal/walletrpc (NewDigestTransport returns nil for an empty user, preserving the U-79 expectation), walletTransport() is now a thin env-reading wrapper so all three app call sites are untouched, and the signer uses the SAME implementation. New CI-permanent tests run against an httptest server issuing a real Digest challenge with the nonce BOUND TO THE CLIENT'S TCP PEER, so a retry on another connection is rejected; two mutations (digest retry skipped, HA1 omitting realm) fail with the right message. A SECOND SELF-INFLICTED GATE ERROR: the first verification called get_balance COLD and aborted on JSON-RPC -13 'No wallet file' — that is normal after a wallet-rpc recreate, and the app self-heals via open_wallet (isNoWalletErr matches 'no wallet'). The correct gate is the app-equivalent sequence open_wallet THEN get_balance. Verified live: open_wallet succeeds, get_balance returns 10,350,999,000,000 piconero, get_transfers returns data, no solvency alerts, and the FILENAME PIN is proven live — sending filename 'whatever' made the wallet load escrow2. XMR_WALLET_PASSWORD is present in .env, so the signer's empty default is not a latent mismatch. SIZING OBSERVATION: hot balance ~10.35 XMR against a 10 XMR/24h ceiling means the unbypassable bound still permits ~96% of the float to leave in a day; ~2 XMR/24h would cap daily loss near 19% while covering legitimate payout volume. Left at the operator's discretion. OUTSTANDING: /health has no wallet component; the app-side drain cron (a signer-refused payout stays 'approved' until re-reviewed); payer-wallet remains on internal_net because its rehearsal client is unidentified.

- U-178 (2026-12-16): item 1 of the operator's remainder list — payer-wallet segmentation. MEASURED FIRST: it is profiles:[rehearsal], so the DEFAULT profile (production) does not run it at all; it publishes no ports; and no active client talks to it over the network — the rehearsal harness (vet/vetlib.py, vet_buyer.py) speaks to the APP over HTTPS, and only maintenance/archive/*.py ever touched wallet RPC directly. PAYER_IP has zero references. It does hold a real wallet file (payer.keys) and it shares the SAME --rpc-login (escrowrpc) as the escrow wallet, so one credential unlocks both — segmentation, not credential separation, is the fix that matters here. Moved to wallet_net (monerod is already there, so its daemon path survives). Proven after recreate: APP_TO_PAYER_IP UNREACHABLE, name unresolvable, PAYER_TO_MONEROD OPEN, and the escrow guarantee still holds (APP_TO_ESCROW UNREACHABLE). Also fixed DOC DRIFT I caused at U-170: README still listed wallet-rpc and payer-wallet under internal_net; the tables now show wallet_net with its members and note that the app has no path there. NOTE for future rehearsal funding: use docker compose exec (network-agnostic) or attach a helper container to wallet_net; an internal_net helper can no longer reach the payer.

- U-180..U-188 (2026-12-16): item 2 step 1 — executePayout extracted so the forthcoming drain cron drives ONE money path. Brace-matched from the LIVE handler, transformed mechanically into a payoutOutcome enum; the handler maps each outcome to the EXACT prior response and the transform asserts no a.deps/writeGenericError/ResponseWriter survives in the money path. F-08 and never-revert-after-send preserved. FOUR SOURCE PINS followed the code (detached-context, no-order-id ledger, N-04 via f2src, U-02 via os.ReadFile); the last two were single-line filename repoints because their asserted strings moved wholesale. Skips on file-not-locatable became Fatal. Three other readers correctly KEEP reading the handler (velocity wiring, the delegation pin, fixme_batch1's F-07 reserved-scan). A MUTATION FOUND A REAL COVERAGE HOLE: disabling the N-04 availability re-check went UNDETECTED by the whole suite, so TestU184PayoutRefusesWhenAvailabilityShrank was added (claim taken, amount above available -> payoutUnavailable, reverted to 'approved', reviewed_by cleared, no tx_hash, no legs). Added TestU182HandlerDelegatesToOnePayoutPath so a cron cannot become a second money path. FOUR mutations now fail for the right reason with the DB live and no skip. PROCESS LESSONS, all mine: I discovered pins one red run at a time instead of ENUMERATING every reader of withdrawal_handlers.go first; my first repoint was an over-engineered concatenation splice that missed because these pins use helpers (f2src/b1src) not an inline directory walk; a splice omitted a newline and welded the handler brace to the next statement; the unused-ctx detector matched a COMMENT then the PARAMETER DECLARATION; a mutation used an undefined identifier (build error); the fixture assumed u62Party returns pgtype.UUID when it returns strings; and a mutation APPENDED text to an asserted token, which strings.Contains still matches — THIRD vacuity class after build errors and pgx arg-count errors. RULE: a mutation must REMOVE or ALTER the asserted token, never extend it. NO CRON YET.

- U-190/U-191 (2026-12-16): item 2 COMPLETE — the payout drain cron. The POLICY FORK was put to the operator rather than decided silently: draining every 'approved' row would collapse the admin's approved->paid decision. Chosen option A: migration 0046 adds withdrawals.payout_attempted_at plus a partial index; executePayout stamps it BEFORE any money moves and the claim revert deliberately does NOT clear it, so a crash mid-broadcast stays retryable; a stamp write failure reverts the claim and returns payoutInternal rather than sending unmarked. RunPayoutDrain retries ONLY stamped rows, builds a minimal App{deps.Pool, vendor} (verified velocityHoldCheck and velocitySetHold touch nothing else) so EVERY app-level guard applies to an automated retry exactly as to a click, and drives the SAME executePayout — never a second money path. Claims use a NULL reviewer so no system actor is fabricated. 5-minute ticker, batch of 20, registered in StartBackgroundWorkers; deferrals raise alertOnce at info under a per-withdrawal key. Tests: an attempted+pre-ACKed row is paid with tx_hash, NULL reviewer and exactly 2 legs, and a SECOND pass does not double-pay; an UNATTEMPTED approval is left alone with zero legs, then an explicit executePayout must stamp it. Fixtures are pre-ACKed because mock GetBalance returns 0 and velocity would fail closed, making the test vacuous. FOUR discriminating mutations: drain drops the attempt predicate, drain skips the serialised claim, attempt not stamped, drain unregistered. I REPLACED a mutation I had flagged as weak (disabling velocityHoldCheck against a pre-ACKed fixture proves nothing) with removing the claim, which the status assertion genuinely catches. MY DEFECT: the import 'fix' added an already-present "time" and the dedup pattern assumed adjacency — the block is now rewritten deterministically. Live ledger recorded at 46 per the U-115 rule after verifying the column exists.

- U-193..U-204 (2026-12-16): item 3 — monerod. (1) nnp:false/read_only:false justifications were STALE (they cited fixuid, but entrypoint ["monerod"] bypasses /entrypoint.sh — PID 1 is monerod, zero fixuid log lines). Now nnp:true + read_only:true, daemon healthy, chain dir writable. (2) RPC was unauthenticated AND unrestricted, readable by nginx/app/wallet-signer. --rpc-login proved GLOBAL (restricted 18089 also 401) and giving the app a credential would reintroduce the hole, since the same credential authenticates to the unrestricted port. A pinned ipv4_address collided with the RUNNING container ('Address already in use'), so a full down/up is required. I also BROKE the command by putting comments INSIDE the folded scalar — '#' is content there (the U-89 rule I already knew); comments now sit above `command: >`. FINAL: wallet_net declares 172.22.0.0/16, monerod pins 172.22.0.2, --rpc-bind-ip 172.22.0.2 so the unrestricted port is reachable ONLY from wallet_net, plus --rpc-restricted-bind-ip 0.0.0.0 --rpc-restricted-bind-port 18089; healthcheck moved to 18089; app uses XMR_DAEMON_URL which daemonURL() already reads — ZERO Go change. The app->daemon path was KEPT because DaemonNettype is fail-open on error in three places. Proven: app/nginx cannot open 18081, wallets can, 18089 reports restricted:true, get_connections refused there. MY VACUOUS PROOF: get_balance returned 10.35 XMR while monerod was DOWN (wallet-rpc caches it); daemon health is now asserted via get_info. MAINNET VIABILITY MEASURED, reversing two wrong claims of mine: sync over Tor to IPv4 peers via SOCKS IS supported (only hidden-service sync is not), and Whonix's Gateway SocksPort is the normal application-proxy pattern, NOT Tor-over-Tor. Through 10.152.152.10:9050: control CONNECTED, Monero P2P 18080 6/6, RPC 18081 4/4. No extra VM, no clearnet: --proxy 10.152.152.10:9050 --p2p-bind-ip 127.0.0.1 plus --tx-proxy tor,... for broadcast; 9051/9052 failed even the control so use 9050. Caveats: SOCKS CONNECT proves exit TCP acceptance, not the Monero handshake, and mainnet pruned sync over Tor is slow. Must NOT survive into mainnet: --testnet --offline --fixed-difficulty --start-mining --mining-threads; XMR_CONFIRMATIONS_REQUIRED must go 3 -> >=10.

- U-205 (2026-12-16): mainnet PREPARATION, additive — nothing flipped. docker-compose.mainnet.yml is an override (compose -f docker-compose.yml -f docker-compose.mainnet.yml up -d, WITHOUT --profile rehearsal) carrying LIST-form commands to avoid the folded-scalar traps that bit me at U-89 and U-204. It drops --testnet/--offline/--fixed-difficulty/--start-mining/--mining-threads and adds --proxy ${TOR_SOCKS} --p2p-bind-ip 127.0.0.1 plus --tx-proxy tor,${TOR_SOCKS},10 so sync goes to IPv4 peers through the Gateway while OUR transactions broadcast over onion. Resolved argv verified: zero rehearsal flags, zero '#' tokens. scripts/mainnet_preflight.sh is read-only and refuses on: confirmations <10, rehearsal flags present, missing --proxy/--tx-proxy, unreachable SOCKS, absent wallet file, <80G free on /mnt/secure_monero, <5G on root, or a running payer-wallet. It is EXPECTED to fail on today's testnet stack and does. SECURITY_AND_OPSEC.md gained a 'Mainnet cutover runbook' with the measured SOCKS evidence and the order of operations; key generation stays the operator's offline ceremony — this repo never creates or handles mainnet keys. Sync expectation stated honestly: hours to a day+ over Tor, and a SOCKS CONNECT is not proof of sync (get_info must show nettype mainnet, outgoing_connections_count>0 and height climbing).

- U-207 (2026-12-16): item 4 — /health had DB, Redis and feed-age but NO wallet component, which is exactly why the U-170 outage (every wallet read 401 through the signer) passed a green smoke gate. Added X-Health-Wallet (ok|mock|unreachable) via a 15s-cached probe with its OWN 4s context, so health polling cannot hammer the signer and a client disconnect is not reported as an outage. HEADER-ONLY by design: a briefly unreachable wallet must not make nginx mark the app unhealthy, since pages still serve and checkout fails closed independently. smoke now asserts the header is present and valid AND is 'ok' when XMR_MODE=rpc — the check that would have caught U-170. Reading captcha_prod_gate.go produced TWO LIVE FINDINGS: CAPTCHA_TEXT_ALT=1 is set on the live stack, which is a rehearsal feature, so AssertStartupSafety would REFUSE to start on mainnet (and machine-readable answers currently remove human verification from login/withdrawal/checkout); and PANIC_SENTENCE is absent, leaving the panic stop inert. Both are now preflight blockers, deliberately NOT flipped here because CAPTCHA_TEXT_ALT=0 breaks vetlib solve_captcha and belongs in the cutover. DISK: no reboot needed — docker system df showed 4.745GB of build cache that --keep-storage prunes were leaving intact; a full builder prune -af plus a DANGLING-ONLY image prune (never -a, which would evict digest-pinned images) reclaimed the headroom.

- U-214..U-217 (2026-12-17): the U-207 wallet assertion fired after the operator's reboot and correctly. ROOT CAUSE was MY U-204 DESIGN: monerod exited 128 with 'failed to set up container networking: Address already in use' because I pinned 172.22.0.2 WITHOUT reserving it from Docker's dynamic pool, so after the reboot IPAM gave that address to another container and monerod could never start — not restart-safe. Fixed the CLASS: wallet_net now confines dynamic allocation to ip_range 172.22.128.0/17 and ALL FOUR members are pinned (monerod .2, wallet-rpc .3, payer .4, signer .5), so a pinned address can never be reassigned. SECOND, INDEPENDENT BLIND SPOT: with monerod down, get_balance still returned 10.35 XMR in 0s and X-Health-Wallet said 'ok', because wallet-rpc answers from CACHED state — a wallet answer is not evidence the market can see payments or broadcast. Added a SEPARATE X-Health-Daemon (DaemonNettype via the restricted port, same 15s cache) and a smoke assertion that waits bounded for it (monerod's start_period is long, so racing it would be flaky) and fails on 'unreachable'. Also landed the U-211 pins the failed smoke had blocked: orders status vocabulary scoped to UPDATE orders, and the refund-truth invariant with a self-checking positive control. STILL OPEN: adminDisputeResolve accrues a refund liability without broadcasting (latent funds defect on PAID disputed orders); backup runs as uid 0.

- U-218..U-220 (2026-12-17): REPAIRED the latent funds defect. adminDisputeResolve posted ONLY PostEscrowRefund (an escrow->refund set-aside) and never broadcast, so a PAID disputed order resolved as refunded told the buyer 'refunded' with no coins sent — invisible to the cron (in_escrow only) and to reconcile (keyed on payment_flag='refund_unknown'). It now calls refundOrder, which owns the WHOLE sequence: F-31 re-send guards, broadcast, refund_tx, set-aside, discharge, stock restore, notification. Placement was forced by a LOCK HAZARD: refundOrder UPDATEs orders.refund_tx, which would deadlock against the handler's open transaction that already UPDATEd the same row — so it runs BEFORE pool.Begin, restoring the money-first discipline the other five sites use. The bare accrual was REMOVED, not left alongside (that would double-post). Proven by a pin asserting delegation, absence of a bare PostEscrowRefund, AND that refundOrder precedes pool.Begin, plus a behavioural test that refundOrder on a paid disputed fixture records refund_tx and BOTH leg families and that re-entry does not double-post. SCRIPT HARDENING: a crashed shell left the operator in ~ and my 'cd $(git rev-parse --show-toplevel || pwd)' fallback silently ran the batch in the home directory, which looked like missing files; the fallback is gone and the script now aborts loudly outside the repo.

- U-221..U-228 (2026-12-17): item 6. BACKUPS HAD NEVER WORKED AND LOGGED SUCCESS ANYWAY: pg_dump reads PGPASSWORD not DB_PASSWORD (empty dumps, fe_sendauth); AGE_PUBLIC_KEY was a placeholder (age 'unknown recipient type'); and 'run_once || log ERROR' DISABLED errexit inside the function so the cycle logged 'done:' on total failure. Fixed with PGPASSWORD inline, empty-dump/empty-archive guards, '( set -e; run_once )', a startup refusal unless the recipient starts age1, and umask 077. Dedicated uid 1001:1001, /backup chowned IN PLACE (never recreated), graceful stop still exits 0. THREE MEASUREMENT DEFECTS OF MINE, each costing a rollback: (1) anchors assumed tabs where backup.sh uses spaces; (2) 'docker compose logs' AGGREGATES service history across recreations, so I judged new runs from stale containers; (3) THE ACTUAL BLOCKER — a YAML flow sequence splits on commas, so tmpfs: [/tmp:mode=1777,noexec,nosuid,size=512m] resolved to FOUR entries, three of them invalid mount targets, and 'up' failed at runtime while 'config -q' passed. I had silenced up with >/dev/null 2>&1 and NO exit check, so the container was never recreated and every proof read the old one. Now: tmpfs is a BLOCK scalar asserted to resolve to ONE entry, build/up output is visible with exit checked, and the batch ASSERTS THE CONTAINER ID CHANGED before trusting any proof. Also confirmed cap_drop ALL is effective: root got 'permission denied' on the 1001-owned dir because CAP_DAC_OVERRIDE is dropped.

- U-231..U-241 (2026-12-18): Monero 0.18.3.4 -> 0.18.5.5 BEFORE the mainnet sync and ceremony. Grounded in release notes: 0.18.5.0 adds SOCKS v5 to daemon AND wallet (the Whonix Gateway routing this stack depends on; SOCKS4a cannot carry the auth Whonix's isolated SocksPorts use — why 9051/9052 reset while 9050 worked), restricts sensitive wallet-RPC methods, hardens HTTP client auth; 0.18.5.5 fixes public-key handling when SCANNING FOR INCOMING PAYMENTS and improves failed peer handshakes. Not a consensus emergency (FCMP++ tentatively March 2027); doing it now avoids a SECOND multi-hour Tor resync. Binary versions VERIFIED INSIDE the images before pinning; wallets AND chain backed up to /mnt/secure_monero/pre_u232_* first. Both now 0.18.5.5, daemon at the SAME height 1001080, reachability proofs intact, wallet path OK, both health headers ok. PGP COVERAGE: TestPGPSecondFactorEnforced needs the sr-only TEXT CAPTCHA that CAPTCHA_TEXT_ALT=0 removes in production AND CI, so it probes and SKIPS with an explicit UNVERIFIED reason. Smoke's 24h freshness gate correctly refused to let a skip stand, so TestPGPSecondFactorGateInProcess was added: seeded sessions assert the MOUNTED RequirePGP2FA (privileged without the flag redirect, with it pass, customers and anonymous pass, exempt paths reachable, r.Use pinned); three mutations bite. The recorder drift guard was a HARDCODED count; it is now STRUCTURAL and NAMES the uncovered test. MY BUGS: 'cut -d@ -f1' leaves the TAG when deriving a repo; quoted expansion PRESERVES newlines so only the first announced name matched; 'WARNING Test[A-Za-z0-9_]*' matched the guard's own source; and a batch-level rollback discarded a GOOD edit when only the PROOF failed — the mutation now restores just itself. A POSITIVE CONTROL (guard passes unmutated) precedes every mutation. OPEN GAP: nothing proves login sets pgp_2fa_ok only after a VERIFIED PGP challenge.

- U-244..U-255 (2026-12-18): MAINNET CUTOVER DONE and a reboot REVEALED A REAL FOOTGUN. The stack was restarted without -f docker-compose.mainnet.yml and came back on TESTNET (--testnet --offline --start-mining, height 1001080) against a mainnet wallet; Monero refused with 'Mainnet wallet cannot be opened as testnet wallet', so it failed CLOSED — but the market was silently broken. Correctness depended on remembering a flag, so Onionshop.sh now DERIVES the network from the wallet's unencrypted .address.txt (4/8 mainnet, 9/B testnet) and selects the compose files itself; the base file and CI behaviour are unchanged. A nettype_check compares the RUNNING daemon against the wallet network and FAILS loudly naming both on mismatch; proved by misclassifying the prefix and running status (non-destructive). After the correct start, height RESUMED at 1.49M/3.83M (39%) — chain preserved on the volume — wallet open, address 42WkAzoj… confirmed, all health headers ok. ALSO THIS ARC: restricted RPC reports 0 peers while the unrestricted port shows 2 (reporting artifact); 'procReady not received' + intermittent 401 were PID EXHAUSTION (252/256 during refresh, 9 at rest), pids_limit raised to 1024; my preflight checked paths that are not the bind source and raised a FALSE wallet blocker (now derived from compose, plus a mainnet 4/8 address check, and archive counting works stack-DOWN). MY OWN BUGS: the restore-height refresh was issued through the failing exec and silently never applied (reply now checked); I called wallet-rpc with Basic when it demands Digest MD5; and I wrongly blamed .env quoting when the credential was identical in all three views (passlen 48, no spaces). Restore height remains UNSET — optional post-sync optimisation, not a defect.

- U-244..U-258 (2026-12-18): mainnet cutover done. A reboot revealed that correctness depended on remembering -f docker-compose.mainnet.yml: the stack came back on TESTNET against a mainnet wallet and Monero refused ('Mainnet wallet cannot be opened as testnet wallet') — fail-closed, but the market was silently broken. Onionshop.sh now DERIVES the network from the wallet's unencrypted .address.txt (4/8 mainnet, 9/B testnet), picks the compose files itself, and nettype_check FAILS loudly naming both networks on mismatch; proved by misclassifying the prefix and running status (non-destructive). Base file and CI unchanged. MY DEFECT: I applied the same fix twice (U-255 then U-257) because the second script checked only its own marker, leaving two derivation blocks, two nettype_check definitions and two calls; deduplicated by MARKER with explicit count assertions (exactly one of each). Also landed: wallet-rpc pids_limit 256->1024 (252/256 during refresh caused 'procReady not received' and intermittent 401 — NOT credential drift), and preflight now derives the wallet bind source from compose (it had checked wrong paths and raised a FALSE blocker), checks the address for a mainnet 4/8 prefix, and counts archives via a one-shot container so it works stack-DOWN. DROPPED the restore-height optimisation: 'refresh' is not in the signer's readOnly allowlist, the credential was identical in all three views, and my urllib Digest client was the broken component. Scanning from genesis is slow, not broken; no policy widening for a one-off.

- U-259 (2026-12-18): the nettype alarm was ADVISORY ONLY — my own mutation printed FAIL but exited 0, because do_status used 'nettype_check || true' and do_start never called it. A monitoring script checking exit codes would have missed a wrong-network stack. Now status exits 2 (degraded) and start exits 1 on mismatch, and start verifies the OUTCOME rather than only the flags it chose. Proved by asserting the EXIT CODE changes, not just the message.

- U-258/U-260 (2026-12-18): ./Onionshop.sh status now reports RUNTIME truth — daemon height/target/percent or 'synced at N', TRUE peer count from the unrestricted port (restricted RPC suppresses peers), and wallet scan errors over 10m. watch_sync.sh deleted; one operator tool. MY TWO BUGS: grep with NO match exits 1 and under set -euo pipefail that KILLED status before the peer/wallet/health lines printed (the same no-match-grep trap hit earlier in this repo) — all such pipelines are now wrapped '{ ...; } || true'; and my first mutation disabled only the 'synchronized' branch so the elif still printed, making the proof ineffective. The mutation now blanks the DATA SOURCE and asserts the line becomes 'unreachable' with no sync variant surviving, plus a positive control counting each new line exactly once.

- U-261/U-262 (2026-12-18): status peer count read 0 while blocks arrived — I had grepped get_connections for '"connection_id"', a field Monero does not emit. Now uses get_info on the UNRESTRICTED port (out=12 in=0 observed); prints 'peers: out=N in=M' or 'unavailable', proved by blanking the source. MY VERIFICATION BUG: I used 'grep -q' in a pipeline, an early-exit reader that gives the writer SIGPIPE so pipefail reports failure — the same trap recorded earlier in this repo. Verification now CAPTURES the output once and matches with case, never an early-exit reader.

- U-263 (2026-12-18): fx feed had NO retry — a failed fetch logged and waited a full 900s tick. Upstream is CoinGecko's PUBLIC API reached through a SHARED Tor exit, so a 429 is usually other users' per-IP budget, not ours (~96 req/day). With a 900s cadence and a 30-min staleness window, one transient 429 could push the feed stale and fail checkout CLOSED for ~15 minutes. Added retryDelay(fails,interval): 60s/120s/240s backoff, capped at the configured cadence, reverting to 900s on success or after the third retry; the tick loop uses it and LOGS each retry. Steady-state request volume is unchanged (shortening the interval would worsen 429s through a shared exit). Pure function unit-tested incl. the never-exceed-cadence case, plus a pin that the loop calls it and logs it; three mutations bite. Deliberately NOT done: raising feed_stale_min (a stale feed blocking checkout is the correct failure direction).

- U-264 (2026-12-19): mainnet sync FROZE ~3h at height 2250272; I first misread it as heavy-block slowdown. monerod logged 'now disconnected from the network' / 'no suitable outbound connections' while get_info KEPT reporting outgoing_connections_count=12 — the peer count is STALE when peers die, so 'peers: out=12' is NOT evidence of health. CPU 1.88%, load 0.62 (idle, not verifying); SOCKS5 still answered 0500. 'restart monerod' re-dialled fresh circuits and resumed at ~930 blocks/min, CPU 46%; chain persisted on the volume. Truthful stall signal: busy_syncing=false WITH synchronized=false. Added a pure sync_state classifier (tested across all four combinations plus empty) and status now prints STALLED with the remedy and EXITS 2, proved by forcing the branch and asserting message AND exit code. Deliberately NOT auto-restarting: once funded an automatic restart could interrupt payment detection and mask a recurring fault. MY TEST-HARNESS BUG: a positional 'set --' loop left $3 unbound under set -u for the empty case; replaced with an explicit check() helper.
