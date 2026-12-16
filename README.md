# OnionShop

A Tor-only, server-rendered anonymous marketplace with Monero escrow, written in Go.
No JavaScript anywhere (`script-src 'none'`), no client-side state, no IP-based
rate limiting, no third-party assets. Every page is HTML rendered by
`html/template`; every money movement is a balanced, append-only double-entry
ledger transaction.

Audience: engineers and operators comfortable with threat models. If a sentence
below claims a property, the code path or test that enforces it is named.

## Contents

1. [Threat model and design principles](#1-threat-model-and-design-principles)
2. [Logical architecture](#2-logical-architecture)
3. [Network topology and egress posture](#3-network-topology-and-egress-posture)
4. [Service inventory](#4-service-inventory)
5. [Request path](#5-request-path)
6. [The money path](#6-the-money-path)
7. [Authentication, sessions and anti-abuse](#7-authentication-sessions-and-anti-abuse)
8. [Reputation: ratings and tiers](#8-reputation-ratings-and-tiers)
9. [Feature surface by role](#9-feature-surface-by-role)
10. [Storage, migrations and retention](#10-storage-migrations-and-retention)
11. [Configuration reference](#11-configuration-reference)
12. [Operations](#12-operations)
13. [Supply chain](#13-supply-chain)
14. [Testing and verification](#14-testing-and-verification)
15. [Known limitations and accepted risks](#15-known-limitations-and-accepted-risks)
16. [Repository layout and workflow](#16-repository-layout-and-workflow)

## 1. Threat model and design principles

- **Anonymity first.** Clients connect only over Tor to an onion address. The
  server never sees a client IP that means anything, so nothing is keyed by IP:
  rate limits use hashed session/user identities (`SECURITY_AND_OPSEC.md`,
  "No IP Rate Limiting").
- **No JavaScript.** CSP is `default-src 'self'; script-src 'none'; ...` and is
  re-emitted by nginx. All interactivity is forms and full page loads, which
  removes an entire class of client-side exfiltration and fingerprinting.
- **No HSTS.** Emitting Strict-Transport-Security for a self-signed onion
  certificate would permanently lock browsers out; a test pins its absence.
- **Own Monero node.** The daemon and wallet run inside the stack; the wallet
  RPC is bound to the internal network with no published port.
- **Escrow, not custody-by-promise.** Buyer funds sit at a per-order subaddress
  until the buyer releases, the inspection window expires, or a moderator rules.
- **Money settles before state flips.** Every transition that moves funds
  (release, refund, dispute resolution, payout) performs the ledger or chain
  action first and only then updates order/withdrawal state; errors abort
  instead of being discarded.
- **Fail closed on price.** Invoices are never priced from a guessed rate:
  production checkout refuses without an operator-set `XMR_USD_RATE` or a feed
  quote younger than two hours.
- **Uniform errors.** Panics and unknown failures render a generic 500 with no
  stack, message or internal detail; 404s redirect anonymous visitors home.

## 2. Logical architecture

![Logical architecture](docs/diagrams/logical.svg)

The app is a single Go binary speaking HTTP over a UNIX socket. nginx
terminates TLS 1.3 and serves static files; Postgres holds all durable state;
Redis holds sessions (fast path), rate-limit windows, CAPTCHA tokens and the FX
quote. `monero-wallet-rpc` is the escrow hot wallet; `monerod` is a private,
offline testnet node for development and rehearsal. `fx-feed` is the only
component with outbound egress.

## 3. Network topology and egress posture

![Network topology](docs/diagrams/network.svg)

| Network | Kind | Members | Purpose |
|---|---|---|---|
| `edge_net` | bridge (has gateway) | nginx, monerod, fx-feed | published ports, Tor reachability, fx egress |
| `internal_net` | `internal: true` (no gateway, no upstream DNS) | app, postgres, redis, monerod, backup, nginx, wallet-signer | all application traffic |
| `wallet_net` | `internal: true` | wallet-signer, monero-wallet-rpc, payer-wallet, monerod | wallet RPC; the app has NO path here (U-167/U-178) |
| `fx_net` | internal bridge | redis, fx-feed | Redis-only rendezvous for the rate quote |

`internal: true` is the reason the old in-app FX refresh could never work: the
network has no gateway and no upstream DNS. The fix was not to give the app
egress but to add `fx-feed`, which publishes a sanity-bounded quote to Redis
with a 2h TTL. On Whonix the Workstation's default route is the Gateway, so the
sidecar's traffic is transparently torified.

nginx publishes `8080`/`8443` on `NGINX_BIND_IP` (default `127.0.0.1`); the host
Tor daemon maps the onion service's ports 80/443 to them. Whonix-Workstation
deployments set `NGINX_BIND_IP=0.0.0.0` and must enforce a host firewall.

## 4. Service inventory

| Service | Image | Networks | Exposure | Notes |
|---|---|---|---|---|
| nginx | pinned digest | edge, internal | 8080/8443 on bind IP | TLS 1.3, static, `/health` |
| app | local build | internal | UNIX socket only | Go, server-rendered |
| postgres | pinned digest | internal | none | append-only ledger trigger |
| redis | pinned digest | internal, fx | none | noeviction, commands renamed |
| monerod | pinned digest | internal, edge | RPC inside compose | `--offline`, pruned, solo mining |
| monero-wallet-rpc | pinned digest (env) | wallet_net | none | escrow hot wallet |
| payer-wallet | same as wallet | wallet_net | none | `profiles: [rehearsal]` |
| fx-feed | local build | fx, edge | egress only | rate quote publisher |
| backup | local build | internal | none | `pg_dump` + age |

## 5. Request path

Middleware order (deliberate, tested): `StripForwardedHeaders` → `Recover`
(generic 500, panic value discarded) → `SecurityHeaders` →
`sessions.LoadAndSave` → `AbsoluteExpiry` → `CSRFLoad` → `RateLimit` →
`CSRFProtect` → `StripSlashes` → routes. Reads fail open and writes fail closed
when Redis is unavailable; `/healthz` is exempt from limiting.

## 6. The money path

1. **Pricing.** Listings are priced in USD cents. At checkout the total is
   converted to piconero via the rate oracle: operator `XMR_USD_RATE` wins,
   otherwise the live feed quote, otherwise checkout refuses (production).
   Fiat display uses the feed's EUR/AUD cross-rates.
2. **Invoice.** Each order gets its own wallet subaddress
   (`create_address`) and a 12-hour payment window; delivery instructions are
   PGP-encrypted to the vendor's published key, and checkout refuses vendors
   without one.
3. **Detection.** A 30s poller queries `get_transfers` scoped to the order's
   subaddress index (bounded responses, 60s client timeout) and requires an
   exact amount at `XMR_CONFIRMATIONS_REQUIRED` confirmations before applying
   `awaiting_payment → in_escrow`.
4. **Escrow.** Vendor ships (`shipped`, auto-release deadline = shipping ETA +
   3 days). Buyer releases, or the cron auto-releases after the window unless a
   dispute is open. Cancellation before payment expires the order; refunds
   return funds to the buyer's refund address.
5. **Ledger.** `PostEscrowRelease` / `PostEscrowRefund` / payout legs are
   balanced double-entry rows in `ledger_entries` with per-leg idempotency keys
   (`UNIQUE`), an append-only trigger (no UPDATE/DELETE) and a deferred
   balanced-legs trigger. Accounts: `escrow`, `refund`, `platform_fee`,
   `vendor_<uuid>`.
6. **Withdrawals.** Vendor requests ≤ available balance (ledger balance minus
   pending/approved requests, under an advisory lock). Admin approves; marking
   `paid` first claims the terminal state, then broadcasts, then records the
   debit — a duplicate POST cannot pay twice, and a failed broadcast releases
   the claim for retry.
7. **Disputes.** Either party opens; a moderator rules `released` or
   `refunded`. The money settles before the ruling is recorded.
8. **Stock.** Checkout decrements atomically with rollback on shortfall;
   cancellation/refund restores units exactly once (`orders.stock_restored`).

## 7. Authentication, sessions and anti-abuse

- argon2id password hashing with self-describing hashes and transparent
  upgrade; dummy verify for unknown users (timing equalization).
- scs sessions: Redis fast path with Postgres durable mirror; HttpOnly, Secure,
  SameSite=Strict, host-only cookies; idle plus absolute expiry.
- CSRF double-submit token on every state-changing form; honeypot field.
- Single-use, HMAC-bound image CAPTCHA per (session, user, purpose). A
  machine-readable text alternative exists **only** for dev/test automation
  (`CAPTCHA_TEXT_ALT=1`) and logs a loud warning; production must leave it
  unset. A screen-reader alternative was deliberately declined — see
  `docs/DECISIONS.md`.
- PGP two-factor authentication (challenge encrypted to your key) with single-use backup codes.
- Operator alert queue (persisted ALERT / MONEY INVARIANT, severity + ack) and a volatility circuit breaker with commercial pause copy.
- Staff (mod/admin) are commerce-excluded; explanatory CSS-only tooltips on the key concepts.
- Optional front-door gate (`ONION_GATE=1`): a no-JS interstitial with a
  server-enforced five-second dwell and a single-use signed pass. Friction for
  naive scripts and a branded threshold — not a DDoS defense; see
  `SECURITY_AND_OPSEC.md` and `deploy/torrc-pow.example`.
- Rate limits (per hashed identity, never IP): `default` 300/min, `login`
  10/5min, `register` 3/h, `captcha` 20/5min, `ticket` 5/h, `message` 30/5min
  (writes only; reads ride `default`), plus a shared `global` 80/min anonymous
  cap against session minting.

## 8. Reputation: ratings and tiers

- Buyers rate a shop 1–5 per order line **after settlement**; ratings stay
  editable for 7 days measured from `released_at`.
- Public reviews appear on shop and listing pages (settled orders only,
  non-empty bodies). Reviewer identity is never rendered: on an anonymous
  marketplace a handle would be a correlation key.
- Tiers are computed from settled order value (never stored counters):
  Newcomer → Bronze 0.25 XMR → Silver 1 → Gold 5 → Platinum 25 → Diamond 100.
  Shown as a header badge, an account progress card, a shop card, and a
  reputation line on every listing card.

## 9. Feature surface by role

- **Buyer:** browse/search/categories, cart, checkout with per-vendor shipping
  choice, payment page with countdown and outstanding balance, orders,
  disputes, messages, tickets, reviews, currency preference.
- **Vendor:** application queue, product and shipping management, PGP key,
  orders (ship), stats, wallet and withdrawals, fee payments, messages.
- **Moderator:** disputes and tickets.
- **Admin:** dashboard, users and roles, vendor queue, orders (force
  cancel/refund), withdrawals review, disputes, audit log (immutable, last
  500), sessions, categories, settings.

## 10. Storage, migrations and retention

- Volumes: `pgdata`, `backup_data`, `appsock`, `uploads_data`; host bind mounts
  under `/mnt/secure_monero/` for daemon and wallet data.
- Migrations are sequential SQL in `db/migrations` (currently 0027), applied and
  recorded in `schema_migrations`.
- Retention (default `RETENTION_DAYS=180`, daily job): purges delivery
  ciphertext and refund addresses of aged terminal orders, aged messages whose
  order is terminal with no open dispute, and `login_history`. Ledger rows,
  accounts, withdrawals, dispute records and live/disputed orders are never
  touched; `TestRetentionPurgesOnlyAgedTerminalPlaintext` pins this.

## 11. Configuration reference

| Variable | Where | Meaning |
|---|---|---|
| `DATABASE_URL`, `REDIS_URL` | app | backends |
| `SESSION_HASH_KEY`, `ONIONSHOP_SECURE_COOKIES` | app | session security |
| `APP_ENV` | app | `production` enables fail-closed settlement pricing |
| `XMR_MODE`, `XMR_WALLET_RPC_URL/USER/PASSWORD` | app | provider selection |
| `XMR_CONFIRMATIONS_REQUIRED` | app | detection threshold (default 3) |
| `XMR_USD_RATE` | app | explicit settlement rate override |
| `RETENTION_DAYS` | app | purge horizon (default 180) |
| `CAPTCHA_TEXT_ALT` | app | dev-only machine-readable CAPTCHA (must be unset in prod) |
| `NGINX_BIND_IP` | compose | publish bind (default 127.0.0.1) |
| `WALLET_RPC_IMAGE` | compose/.env | wallet image, digest-pinned |
| `FX_INTERVAL_SECONDS` | fx-feed | quote refresh (default 900) |
| `AGE_PUBLIC_KEY`, `DB_USER/DB_PASSWORD/DB_NAME` | backup/compose | backup + DB |
| `GOTMPDIR` | host build | Whonix `/tmp` is `noexec`; Go needs a writable tmp |

## 12. Operations

- `docker compose up -d` for the preview stack; `--profile rehearsal` adds the
  payer wallet used by the settlement rehearsal. The compose file is a
  development/preview artefact, not the production deployment.
- Health: app `/healthz` pings Postgres and Redis; nginx probes
  `https://127.0.0.1:8443/health`; compose healthchecks gate startup order.
- Backup: `pg_dump` encrypted to an age public key into `backup_data`.
  Restore drills are a manual pre-mainnet gate.
- Logs: json-file, capped at 10m × 2 per container.
- Pinned images are frozen by design: re-resolve digests, read changelogs,
  rebuild, gate, commit — deliberately.

## 13. Supply chain

- nginx, postgres, redis, the wallet image and both Dockerfile base images are
  referenced by digest; `monerod` was pinned from the start.
- The sqlc tarball fetched during build is checksum-verified inside the
  Dockerfile (cross-checked against upstream checksums where published).
- `app`, `fx-feed` and `backup` are built from this repository only.

## 14. Testing and verification

- Gates on every change: `go build ./...`, `go vet ./internal/server`,
  `go test ./internal/server/...`.
- Contract tests: CSS class contract (templates vs stylesheet), render
  contract, friction/CAPTCHA contract, CSP and header contracts, template
  execution with populated data (catches wrong-struct fields that parse fine).
- Money suite (`TestMoney*`, `TestRetention*`): runs inside the compose network
  against a disposable `pg_dump` clone, asserting release/refund idempotency,
  payout leg replay, terminal-withdrawal refusal, over-balance refusal,
  unbalanced-ledger rejection, append-only enforcement and stock-restore-once.
  It refuses to run against any DSN that does not name `money_test`.
- Settlement rehearsal (`stagenet_rehearsal.sh`): external payment from an
  independent payer wallet (self-sends are not incoming transfers), detection
  at exact amount, escrow, ship, release, vendor credit, withdrawal, approval,
  payout and debit — with assertions after every step.

## 15. Known limitations and accepted risks

- Screen-reader users cannot solve the image CAPTCHA; alternatives were
  declined on security grounds (`docs/DECISIONS.md`).
- The rehearsal chain is a private offline testnet; a peered stagenet payout
  rehearsal, the airgapped view-only wallet ceremony, a backup restore drill
  and a Tor Browser acceptance pass remain manual pre-mainnet gates
  (`PRODUCTION_READINESS.md`).
- Delivery instructions and refund addresses are plaintext at rest until the
  retention horizon; PGP encryption covers delivery notes in transit to the
  vendor only.
- Fiat display rates depend on a Tor-routed third-party oracle; settlement
  uses the operator rate or a fresh quote and fails closed otherwise.

## 16. Repository layout and workflow

- `cmd/onionshop`, `cmd/onionshop-fx`, `cmd/onionshop-thumbs`; `internal/server`
  holds handlers, stores, ledger, escrow, sessions, CAPTCHA, tiers, retention;
  `web/templates` and `web/static` the no-JS UI; `db/migrations` the schema;
  `docs/` decisions and readiness; `vet/` the rehearsal client library.
- Workflow: `origin/main` is ground truth before any edit; changes pass the
  gates, deploy through compose, are verified live, recorded in the single
  `STATUS.md` report, and committed with explicit path staging (never
  `git add -A`). GitHub credentials live in an untracked, gitignored `CRED`
  file.

## Appendix: quickstart preserved from the previous README

## Quick start (Debian 13 minimal)

```sh
git clone <your-repo> OnionShop && cd OnionShop
sudo ./install/install.sh --dev                     # bootstrap, secrets, dev TLS, migrations, stack
sudo ./install/install.sh --onion <host>.onion      # real onion SAN certificate
sudo ./install/install.sh --whonix --onion <host>.onion
./install/install.sh --check-only                   # read-only preflight, no root needed
```

Idempotent: keeps existing `.env` values, applies pending `db/migrations/*.up.sql`
in order (tracked in `schema_migrations`), waits for the nginx→app health path.
Help Center: `/help`, `/help/buyers`, `/help/vendors`, `/help/admins`.
