# Production readiness and deployment sequence

## Supported browser and TLS policy

OnionShop is intended to support **Tor Browser only**. This policy cannot be reliably enforced by the server, because clients can proxy other browsers through Tor and user-agent strings are spoofable.

Configure nginx with a self-signed ECDSA P-384 TLS certificate whose exact DNS SAN is the service's v3 `.onion` hostname. The certificate key is separate from the Tor service's Ed25519 key. Tor's onion protocol provides endpoint authentication independently; the self-signed TLS key is not cryptographically derived from or authorized by that onion key.

Do **not** use public CA-issued certificates, publish certificate/SPKI hashes, or enforce SPKI pinning. Do not advise users to bypass browser certificate warnings or import a trust root. A matching SAN validates the hostname but does not establish trust in an arbitrary self-signed certificate. Tor Browser behavior must be tested on a clean profile for the exact supported release. If it warns, stop deployment and resolve the compatibility question; do not weaken the policy or train users to ignore warnings.

The repository's certificate generator creates the required self-signed ECDSA P-384 certificate and exact onion SAN, but its output has not been independently confirmed warning-free in Tor Browser. Certificate generation is not proof of browser acceptance or a production security certification.

## Required deployment order

1. Prepare and test encrypted storage, swap policy, host firewall, OS hardening, time source, and recovery on disposable infrastructure. Review firewall rules for Docker forwarding and Tor egress; never first-test remote firewall changes over the only admin path.
2. Establish and test local-console and private-onion admin access before enabling restrictive firewall rules.
3. Provision unique application/database/Redis/Monero-RPC secrets. Generate an age identity offline; only its public recipient belongs on the backup host. Keep DB and application data on encrypted storage.
4. Create the Tor v3 onion service and record its hostname. Generate the self-signed cert with that exact DNS SAN using `scripts/gen-certs.sh '<hostname>.onion'`. Verify SAN, key match, dates, and nginx-readable permissions. Then test the HTTPS site in the exact supported Tor Browser build on a clean profile. Do not proceed if it warns.
5. Review and verify every external image digest and platform, including tag-only images, against upstream registry metadata. Independently review the Monero node/wallet posture (view-only vs hot), RPC exposure, and credentials.
6. Confirm host loopback port 8080 redirects to HTTPS and 8443 serves TLS; Tor maps onion port 80 to 8080 and 443 to 8443. nginx proxies to the app over the internal Docker network (the compose reality; see AUDIT.md §1). Test health and request flow end-to-end against /healthz — the only health route registered in internal/server/router.go (/health returns 404); the nginx health location already proxies to it.
7. Test network routes and egress by service; Docker internal networks do not by themselves prove host firewall safety, DNS policy, or Tor-only node connectivity.
8. Run migrations and Go/sqlc tests on disposable data; exercise auth, checkout, invoice polling, escrow, withdrawals, messaging friction, and audit behavior.
9. Create an encrypted backup, move it off-host, and restore it with the offline age identity into an isolated environment. Verify migration state, representative records, ledger balance, and audit continuity.
10. Assign operational ownership for image/dependency updates, canary refresh/signature, secrets rotation, restore drills, and incident response. Test panic/key-destruction procedures on disposable infrastructure.

## Local validation commands

These are syntax/build checks only, not production security evidence:

```sh
sqlc generate
go test ./...
go vet ./...
bash -n scripts/*.sh install/install.sh
docker compose config --quiet
docker compose build
```


## Debian 13 quick start (development preview)
```sh
sudo ./install/install.sh --dev                  # bootstrap Docker, secrets, dev TLS, migrations, stack
sudo ./install/install.sh --onion <host>.onion   # real onion SAN certificate
./install/install.sh --check-only                # preflight, no side effects
```
The installer is idempotent and applies db/migrations/*.up.sql in order with a schema_migrations ledger. Migration 0023 begins with DROP VIEW IF EXISTS account_balances; so it applies cleanly on databases whose view still carries the pre-0009 balance_piconero column name (Postgres refuses CREATE OR REPLACE VIEW when a column name changes); it also backfills unbalanced historical ledger rows before installing the double-entry constraint trigger. Where /tmp is noexec (Whonix), export GOTMPDIR=$HOME/.gotmp before go test. A green preview stack is not production clearance.

## Deploying updates with deploy.py

`python3 deploy.py` automates the full update cycle: git pull, build/vet/test, Postgres
readiness, idempotent migration application (psql + schema_migrations ledger, mirroring
install.sh — no local psql required; SQL runs via `docker compose exec -T postgres`, which
works with the container's read-only rootfs), `.env` hygiene (generates HONEYPOT_FIELD if
absent), `docker compose up -d --build`, and health verification against `/healthz`. Flags:
`--no-pull`, `--skip-tests`, `--restart-only`, `--db-only`. Hosts with Go < 1.21 cannot parse
the three-part `go 1.25.0` directive in go.mod; there the script skips local build/test and
compilation is verified by the golang:1.25 image build instead.

## Settlement evidence (testnet rehearsal)

Proven with an **independent payer wallet** (self-sends are not incoming
transfers): external payment → exact-amount detection at ≥3 confirmations →
`in_escrow` → ship → release → vendor credit → withdrawal → approval → `paid`
payout with vendor debit.

Fixes required: `order_id` uuid cast in ledger posts; credit-before-state with
surfaced errors; withdrawal reads `amount_xmr` + balance guards; `get_transfers`
scoped to the order subaddress with a 60s timeout.

Still gated: airgapped view-only ceremony, backup restore drill, Tor Browser
acceptance pass, peered stagenet payout rehearsal.

## Settlement rate gate (mainnet blocker)

XMR invoices are priced by `ratesOracle`. `FetchRates` is a stub and the live
EUR/AUD feed cannot egress (`internal_net` is `internal: true` by design), so
without intervention every invoice uses the built-in **$150/XMR** default.
Before mainnet the operator MUST either set `XMR_USD_RATE` in `.env` to a
deliberate rate, or implement a Tor-routed live XMR/USD feed. The rate and its
provenance are now shown site-wide and locked on the payment page.

## Settlement rate: live feed

Settlement now uses a live XMR/USD quote fetched by the Tor-egress `fx-feed`
sidecar, published to Redis with a 2h TTL and shown with its age site-wide and
on the payment page. Operator override (`XMR_USD_RATE`) takes precedence.
Before mainnet: confirm the feed is fresh in production, and decide the
staleness policy (currently: refuse quotes older than 2h, fall back to a
labelled default rather than silently pricing at a stale rate).

## Retention policy (180 days)

A daily job purges plaintext older than `RETENTION_DAYS` (default 180):
terminal-order delivery ciphertext and refund addresses, aged messages whose
order is terminal with no open dispute, and `login_history`. Ledger rows,
accounts, withdrawals, dispute records and live/disputed orders are never
touched. Covered by TestRetentionPurgesOnlyAgedTerminalPlaintext.

## Settlement fails closed

With `APP_ENV=production`, checkout refuses to create an invoice unless the
settlement rate is trustworthy: either an explicit `XMR_USD_RATE`, or a feed
quote younger than two hours. A built-in default is never used to price a real
order — at XMR ≈ $386 a silent $150 fallback misprices by ~2.5x. The payment
page states the rate **locked into that order** (derived from its stored USD
total and piconero amount), not the current market rate.

## CAPTCHA text alternative is opt-in

`captchaTextAlt()` now requires `CAPTCHA_TEXT_ALT=1`. The previous `!= "0"`
default exposed the answer as machine-readable text in any deployment that
forgot the variable. The dev/preview compose sets it to 1 for the rehearsal
spider; **production must leave it unset or 0**.

Accessibility decision (closed): no screen-reader/text/audio CAPTCHA alternative
will be implemented — every machine-readable alternative defeats the human-proof
step. See docs/DECISIONS.md. The image CAPTCHA plus rate limits and honeypot remain
the bot boundary; `CAPTCHA_TEXT_ALT` is a dev-only, opt-in escape hatch.
## Proven in gates (2026-12-10)
- Escrow state machine + DB CHECK parity; commission locked at checkout; refunds never charged.
- Withdrawal-legs invariant regression (create/catch/alert/heal); overpay tiers; stock restore.
- Breaker trip/resume CI regression (injected quotes); manual-pause protection; durable guard.
- Confirmation policy unit pin; mainnet >=10 startup guard.
- Staff commerce exclusion live-proven per role; alert queue persistence + ack live-proven.
- SQLi audit: parameterized everywhere; least-privilege session role regression.
- Help content aligned with behaviour; tooltips CSP-safe.

## Outstanding before mainnet (evidence, not features)
- [ ] XMR wallet ceremony + own-node sync/pruning posture verified on the production host.
- [x] CI smoke gate (U-40): scripts/smoke.sh + CI `smoke` job — compose boot, ingress headers exactly once, 301/405/dotfile/uploads CSP, redis-down 503, postgres-down fail-fast; caught and fixed the location add_header inheritance gap and COOP/COEP duplication.
- [x] /healthz genuine readiness (U-40): DB+Redis pings with X-Health-DB/Redis/Feed-Age component headers; postgres loss fatals at boot (refusal logged); redis loss reports 503 while sessions fall back to Postgres.
- [x] Self-signed ECDSA P-384 cert, SHA-384 signature, exact ONION_HOST SAN; TLS 1.3 AES-256-GCM/P-384 proven by live negotiation in smoke (U-41). Remaining operator step: clean-profile Tor Browser test on the production hostname.
- [ ] Whonix Gateway/Workstation isolation, LUKS/firewall/Dropbear recovery drills.
- [x] Canary/incident ownership + mechanism (U-43); development activation verified (v4 Ed25519 pin, first statement published, /canary + /canary.txt live). Remaining operator steps: production-host activation, offline-key backup restore drill. Procedure: SECURITY_AND_OPSEC.md 'Canary operations runbook' (U-54).
- [x] Compose image digest pinning (mutable tags remain). (U-46: registry-verified digests + source/resolved-config drift pins.)
- [x] Register-path username enumeration review (uniform responses/timing). (U-45: pins + live parity probe; copy reveals nothing, friction-first, floor+bucket held.)
- [x] Feed staleness alerting (U-42): watchdog warns (high) on stale quote and announces recovery; checkout fails closed. Remaining operator step: confirm sidecar liveness monitoring on the production host.
- [ ] Secret rotation for production (DB/Redis passwords, deploy PAT); dev .env values must not ship.
- [ ] Honeypot field name is public by design (open source); accepted risk, mitigated by CAPTCHA + rate limits — document, do not pretend hidden.
