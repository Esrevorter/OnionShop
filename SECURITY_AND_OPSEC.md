# Security & Operational Security (OpSec) Guidelines

> **Threat model:** assume adversarial Tor relays, possible host seizure, and sensitive operator network identity. A checklist is not a security audit.

## 1. Onion service, browser, and TLS policy

- Do not log, store, or use client IP addresses. Keep public app listeners off routable interfaces; nginx should be host-loopback-only and proxy to app via UNIX socket.
- Protect Tor v3 identity on encrypted storage; keep public storefront and private admin onion identities separate.
- Rate limits must not use client IP. Use authenticated identities and CAPTCHA/honeypot friction as appropriate.
- Use UTC, minimize logs, and do not ship sensitive logs off-host.
- **Supported browser:** Tor Browser only. This is a project policy, not an enforceable client restriction; other browsers can be proxied and user-agent strings spoofed.
- **Certificate format:** self-signed ECDSA P-384 TLS leaf, exact DNS SAN equal to the service's v3 `.onion` hostname. Generate with `scripts/gen-certs.sh <hostname>.onion` after onion creation. Use the private key only at nginx.
- The TLS public/private key is separate and random, not the Tor Ed25519 key and not cryptographically onion-key-bound. Onion protocol authenticates the endpoint independently. SAN matching validates hostname identity under certificate rules, but does not make an arbitrary self-signed certificate trusted.
- **Never use public CA-issued certificates for this project. Never publish or enforce SPKI/certificate-hash pins.** No CA trust and no brittle pins are part of OnionShop policy.
- Never advise users to bypass certificate warnings or import an unverified trust root. Test the exact supported Tor Browser version/profile. If it displays a certificate warning, do not deploy until the Tor Browser behavior is understood and a compatible trust path meets policy.
- Do not enable HSTS for this deployment; retain safe recovery/rotation options.

## 2. Network and host controls

- Review nginx, Tor, Docker, and host firewall together. Tor port 80 maps to nginx redirect listener 8080; onion port 443 maps to TLS listener 8443.
- App/nginx uses the shared UNIX socket; health checks should exercise the actual proxy/socket route.
- Docker internal networks do not by themselves prove host firewall safety, DNS policy, or Tor-only egress. Audit each service.
- Apply LUKS2, swap, nftables, systemd, and private-onion Dropbear through host-specific reviewed procedures and test recovery first.
- Verify external container image digest/platform against upstream metadata.

## 3. Whonix Deployment Specifics

When deploying on Whonix, the Hidden Service **must** terminate on the **Whonix-Gateway**, while the application runs on the **Whonix-Workstation**. This avoids the unsupported and dangerous "Tor over Tor" anti-pattern.

1. **Gateway Configuration**: The Gateway's `/etc/tor/torrc` must forward to the Workstation's internal IP (e.g., `10.152.152.11`):
   ```text
   HiddenServiceDir /var/lib/tor/onionshop/
   HiddenServicePort 80 10.152.152.11:8080
   HiddenServicePort 443 10.152.152.11:8443
   ```
2. **Workstation Configuration**: In the Workstation's `.env`, set `NGINX_BIND_IP=0.0.0.0` so the Gateway can reach the nginx container.
3. **MANDATORY FIREWALL RULE**: Because `0.0.0.0` exposes the ports to the Workstation's entire network, you **must** configure the Workstation's host firewall (e.g., `nftables` or `iptables`) to drop all inbound traffic to ports 8080 and 8443, **except** from the Gateway's internal IP (`10.152.152.10`). 

   Example `nftables` rule:
   ```nft
   table inet filter {
       chain input {
           type filter hook input priority 0; policy drop;
           # Allow established/related
           ct state established,related accept
           # Allow loopback
           iifname "lo" accept
           # Allow SSH from admin (adjust as needed)
           tcp dport 22 accept
           # ALLOW NGINX *ONLY* FROM WHONIX-GATEWAY
           ip saddr 10.152.152.10 tcp dport { 8080, 8443 } accept
       }
   }
   ```
   Failure to apply this firewall rule when using `NGINX_BIND_IP=0.0.0.0` constitutes a critical security misconfiguration.

## 4. Data, payments, and recovery

- Do not commit or bake secrets. Verify database grants and Redis policy against actual code/config.
- Poll payment services; do not add inbound webhooks. Verify ledger transactions/idempotency and financial workflows.
- Encrypt backups with age to an offline-generated public recipient; keep private identity offline and run restore drills.
- `rm`/`shred` are not reliable erasure on SSDs, snapshots, copy-on-write or journaled filesystems. Persistent denial requires tested cryptographic key destruction.

### 4.1 Account recovery SOP (AUDIT.md §2)

Support-desk social engineering is the #1 account takeover vector. The policy is **no silent recovery**:

- **Password reset:** only possible after authentication by any *remaining* second factor (PGP challenge decryption + single-use backup codes for privileged roles). There is no email/SMS path — the deployment has no email dependency (AGENTS.md: no third-party requests).
- **Lost all access (Buyer/Vendor):** explicit **no-recovery**. The account is closed; wallet balances follow the escrow/settlement rules at closure (funds already credited to the internal balance can be withdrawn to a fresh Monero address only via PGP-signed request from the address published on the account's vendor page / prior order correspondence, reviewed by an admin). Never to an address supplied only in the recovery request itself.
- **Privileged roles (Mod/Admin):** recovery requires a **PGP-signed** request verifiable against the pubkey fingerprint stored on the account at creation (`users.pgp_public_key`), signed from that key, plus out-of-band confirmation over a second channel (e.g., the other admin's established onion chat). An account with no registered PGP key cannot be recovered — treat it as burnable and keep spare admin accounts.
- **Audit logging:** every step of any recovery interaction (request received, verification attempts, decision, actions taken) is recorded in the admin audit log with actor, target, and outcome; refusals are logged too, so probing attempts are visible.
- Support staff never ask for, accept, or record a password, PGP private key, or backup code. A request that contains one is refused and logged.

### 4.2 Two-step personal-phrase login (implemented)

`POST /login` step 1 accepts the username only and re-renders the form showing the account's personal phrase **before** any password is accepted, so users can detect mirror/clone sites. Unknown and phrase-less users both render an empty phrase (no enumeration signal); legacy single-POST clients still work (progressive UX, not an enforcement gate). Ledger-side immutability hardening ships in `db/migrations/0023_ledger_hardening.up.sql` (view fix, deferred double-entry constraint trigger, append-only trigger re-assertion).

### 4.3 Product image pipeline (`internal/image/scrub.go`)

Vendor listing pictures are never stored as uploaded:

- **Size gates:** handler clamps with `http.MaxBytesReader`; `Scrub` re-checks `MaxInputBytes` (10 MiB) and caps decoded dimensions at `MaxPixels` (50 MP) before allocation — the real decompression-bomb defense.
- **Magic-byte validation:** format is sniffed from content, not filename; only JPEG, PNG, GIF, TIFF decode. Anything else returns `ErrUnsupported`, mapped to a generic user-facing rejection (original error detail never leaves the process).
- **Metadata scrubbing by re-encode:** JPEG → JPEG q80 (EXIF/GPS/thumbnails dropped); PNG → re-encoded via opaque RGBA draw so tRNS/gAMA/tEXt/iTXt/zTXt chunks die; GIF → rewritten without Comment extensions; TIFF → always re-encoded as PNG (heavy EXIF carrier). The output extension is server-derived (`.jpg`/`.png`/`.gif`), never client input. SVG is not accepted at all (script/XXE surface).
- **Storage naming:** object name is `hex(SHA-256(scrubbed bytes))` — deterministic, deduplicating, and free of any user-chosen path component.
- **Honeypot field name:** randomized per deployment via `HONEYPOT_FIELD` in `.env` (generated by `install/install.sh`, injected by `docker-compose.yml`); templates render it through the `HoneypotField` func with `aria-hidden="true" tabindex="-1" autocomplete="off"`.

## 5. Production readiness

Follow `PRODUCTION_READINESS.md`. Production requires actual Tor Browser TLS behavior testing, host/network verification, integration checks, and successful backup restoration; docs do not substitute for evidence.


## 6. Monero settlement posture (implemented)
- **Own node mandatory.** `monerod` runs in the AppVM; remote nodes would observe our IP, requested txids and timing.
- **wallet-rpc is internal-only:** compose `internal: true`, **no `ports:`**. Published Docker ports install iptables ACCEPT rules ahead of host firewall rules, so publishing the wallet RPC would defeat default-deny.
- **Dev chain:** private testnet (`--testnet --offline --fixed-difficulty 1`) with a matching `--testnet` wallet-rpc. `--regtest` is daemon-only (wallet-rpc 0.18.3.x rejects it) and `generateblocks` is regtest-only; testnet mining uses the legacy `/start_mining` endpoint. Never point a dev chain at mainnet keys.
- **Mainnet posture before real value:** view-only wallet generated airgapped (address, private view key, restore height); the spend key never touches the server; payouts signed offline. A hot wallet changes the threat model and needs separate review.
- **No address reuse:** one subaddress per order, never rebound. Amounts are integer piconero; the money path contains no floating point.
- **Delivery privacy:** buyer address/instructions are encrypted to the vendor's public key at checkout; the server stores ciphertext only and performs no decryption. Vendors without a published key cannot receive orders.
- **Refunds:** a buyer-supplied refund address is required at checkout so every refund path returns value on-chain instead of stranding it in an internal pool.

## FX egress posture

The app container has no external egress by design; the open.er-api.com refresh
therefore always fails and is expected to. Any future live-rate feed must be
routed through Tor with an explicit egress policy — never by attaching the app
to a routable network. Until then, settlement uses the operator-set
`XMR_USD_RATE` (labelled in the UI) rather than a silent market assumption.

## FX egress: implemented sidecar

`internal_net` is `internal: true`, so it has no gateway and no upstream DNS —
that, not Tor, is why the old in-app refresh always failed. `fx-feed` sits on
`edge_net` (egress) plus `fx_net` (Redis only). On Whonix the Workstation's
default route is the Gateway, so the sidecar's traffic is transparently
torified. It holds no database, wallet or node access. The app reads the
published quote from Redis and labels its age; `XMR_USD_RATE` still overrides
settlement explicitly, and a stale/absent feed falls back to a labelled default.

## CAPTCHA boundary

The image CAPTCHA is the human-proof gate. No text/logic/audio alternative exists
by design (docs/DECISIONS.md): machine-readable challenges are solvable by the
bots they would be meant to stop. `CAPTCHA_TEXT_ALT=1` exposes the answer for
dev/test automation, warns loudly at first use, and must never be set in
production. Note that the dev/preview compose sets it — that file is not a
production artefact.

## Front-door gate: scope and limits

`ONION_GATE=1` serves a no-JavaScript interstitial at the anonymous index: a
pulsating onion, a five-second dwell enforced **server-side** (`gateReady`),
and a single-use HMAC pass bound to the session, burned in Redis. Authenticated
sessions and /login, /register, /healthz, /captcha, /static bypass it.

What it does: raises the per-session cost of naive scripted clients and gives
the marketplace a branded threshold. What it does NOT do: stop DDoS. Volumetric
traffic exhausts the intro point or socket before this handler runs, and a
determined client skips or replays the page. The actual defenses are Tor's
onion-service proof-of-work (`deploy/torrc-pow.example`), global nginx
connection/request backstops (`nginx/limits.conf.example`), and the app's
identity-keyed rate limits. The interstitial adds no JavaScript and changes no
CSP directive.

- **Least-privilege DB session (U-38):** the pool `SET ROLE onionshop_app` (NOLOGIN, no superuser/createrole/bypassrls) after connect; `pg_authid` and `COPY ... PROGRAM` are refused to the app session. The bootstrap role stays superuser for ops/gates only (PG16 cannot demote it).
- **Staff commerce exclusion (U-23/U-31):** mod and admin cannot buy, sell, hold buyer wallets, or open tickets/disputes; guards and nav enforce server-side.
- **Volatility breaker (U-29):** auto-pause with commercial copy, hysteresis resume, manual pause never auto-cleared; trips/resumes raise operator alerts. No external alert webhooks.

## Image supply chain (U-46)

Every external compose image is pinned by registry digest (`image:tag@sha256:…`; the tag is for humans, the digest is authoritative). Local images — produced by any service's `build:` section (app, backup) and reused by build-less services (fx-feed rides the app image) — are the sanctioned exceptions. Refresh procedure: pull the new tag deliberately, resolve its digest (`docker manifest inspect`), review the upstream change, update the pin in docker-compose.yml, run the smoke gate, commit. Never `latest`, never tag-only. `WALLET_RPC_IMAGE` overrides must also carry `@sha256:` — the smoke gate checks the resolved config, not just the source. Drift fails the U-46 pins.

## Canary operations runbook (U-54)

The server is verify-only: it holds a pinned PUBLIC key, never signs, never
auto-refreshes. The signing key lives offline, airgapped. Owner identities and
the panic sentence live in .env only. This runbook is the whole procedure.

### 1. One-time setup (airgapped machine)

    gpg --quick-gen-key "OnionShop Canary (operator)" ed25519 sign 1y

GUARD: the fingerprint MUST be 40 hex chars (v4). 64 hex means a v6 key, which
the server's verifier cannot parse. Ed448 forces v6 — do not use it, and never
pass --rfc9580. Check:

    gpg --list-keys --with-colons <FPR> | awk -F: '/^fpr:/{print length($10)" hex: "$10; exit}'

Export the PUBLIC key and pin it on the server as ONE line:

    gpg --armor --export <FPR> > canary-pub.asc
    base64 -w0 canary-pub.asc     # paste as CANARY_PGP_PUBKEY=<that line> in .env

Also set in .env: OWNER, THEBACKUPOWNER, PANIC_SENTENCE. The sentence must
contain no '$' or '#' and no trailing space (compose interpolates; the panic
compare is exact, constant-time). Keep an offline copy of the sentence.

Reload by RECREATE, never 'compose restart' (env is baked at create time):

    docker compose up -d app
    docker compose exec -T nginx nginx -s reload

Verify: Admin > Canary must show the pinned fingerprint, character-for-character
equal to the airgapped one. If no fingerprint renders while .env is set, the
value is unreadable (truncated base64, raw multi-line armor, or a v6 key).

### 2. Monthly publication

Statement template (the parser requires the exact Issued:/Next-Update: lines,
YYYY-MM-DD; cadence ~30 days):

    OnionShop Operator Canary — <YYYY-MM-DD>

    As of the date below, the operator of OnionShop states that:
    - I am not under any gag order, subpoena, or legal compulsion to conceal information.
    - The service has not been compromised, seized, or covertly controlled.
    - I retain sole control of the signing keys and the service infrastructure.
    - All escrow funds are accounted for and no orders have been interfered with.

    Issued: <YYYY-MM-DD>
    Next-Update: <YYYY-MM-DD + ~30 days>

Sign and round-trip on the airgapped machine:

    gpg --clearsign --digest-algo SHA512 -u <FPR> canary-<month>.txt
    gpg --verify canary-<month>.txt.asc

Paste the whole clearsigned blob into Admin > Canary > Verify & publish. The
server verifies against the pinned key BEFORE storing: tampered text, wrong
key, or a missing Next-Update line is rejected (422) and nothing is stored.
Then confirm /canary renders the statement and /canary.txt serves the exact
bytes (curl -ks https://<NGINX_BIND_IP>:8443/canary.txt).

### 3. If the deadline passes (dead-man's-switch)

Next-Update lapses -> sitewide banner for 7 days -> durable maintenance
shutdown (reason=canary). Visitors see the status page; staff keep access.
Publishing a fresh statement clears ONLY the canary pause. It never clears an
incident stop or a manual maintenance pause.

### 4. Panic (compromise or gag order)

Admin > Canary > panic form: type PANIC_SENTENCE exactly. A wrong sentence is
a 422 with no action and no oracle. The exact sentence engages a hard stop
(reason=incident), an audit entry, and a critical alert. It does NOT destroy
keys — scripts/panic-wipe.sh is a separate, explicitly confirmed runbook step.
Recovery from incident is manual: investigate, then clear maintenance via
/admin/maintenance. A fresh canary alone will not resume the market.

### 5. Annual rotation (quantum hygiene)

Signatures cannot be broken retroactively; a future quantum adversary could
only forge FUTURE statements while a key stays pinned. The mitigation is
rotation, not exotic curves: before the 1-year expiry, generate a new v4
Ed25519 key, update CANARY_PGP_PUBKEY, recreate the app, publish the new
fingerprint out-of-band, and immediately publish a statement signed with the
new key. AES256 + SHA512 remain the symmetric choices (~128-bit post-quantum).

### 6. Private-key custody

The private key never touches the server. Back it up offline only:

    gpg --armor --export-secret-keys <FPR> | age -r <offline-recipient> -o canary-priv.age

The offline-key restore drill remains a PRODUCTION_READINESS gate.

### 7. Troubleshooting

- 64-hex fingerprint / parse error 'first packet was not a public/private key'
  -> v6 key (Ed448 or --rfc9580). Regenerate as v4 Ed25519 sign-only.
- No fingerprint on the console although .env is set -> unreadable pin: use
  base64 -w0 (unwrapped); raw armor cannot survive a line-based .env.
- Changed .env but nothing changed -> you used 'compose restart'; use up -d.
- Panic sentence never matches -> '$'/'#' interpolation or trailing whitespace
  in .env; re-set the value and re-test on disposable infrastructure.

## Ambiguous refund reconciliation (U-55)

A refund send can fail ambiguously (timeout/EOF/reset after the request was
written): the wallet may or may not have broadcast. The order is latched
payment_flag='refund_unknown', automatic retry is disabled, and a high ops
alert is raised. Force Cancel cannot clear it. The only exit is the admin
reconcile surface on /admin/orders (Finance hub):

1. Check wallet & settle — searches the wallet's out, pending AND pool
   transfers for an exact destination+amount match. An unconfirmed broadcast
   is still a broadcast. If found it records the tx, posts the balanced refund
   legs, restores stock, notifies the buyer and marks the order refunded. It
   NEVER sends. A wallet lookup error fails closed.
2. Re-broadcast refund — only after the settle check found nothing and you
   have verified out-transfers yourself. Type REBROADCAST exactly; the latch
   clears and the single money path (refundOrder) sends once. Fresh ambiguity
   re-arms the latch; refund_tx and the ledger legs guard any double send.

Both decisions are audited (jsonb details) and announce an info ops alert.

A rehearsal with zero latched orders is not a proof: create latched fixtures
(a settle-found fixture matching a real wallet out-transfer, and a unique-amount
rebroadcast fixture) so both paths are always exercised.

Rehearsal lessons: monero-wallet-rpc v0.18.3.4 aborts on an unparseable
destination (logs "Invalid address format", falls back to OpenAlias DNSSEC,
dies on an egress-less network) — a mainnet address on a testnet wallet does
this, so destinations must be validated app-side (U-56). A crash also loses
the wallet's record of its own unconfirmed spends while the daemon keeps them
in its pool; with mining stopped those inputs stay spent and later sends are
rejected as double-spends. Keep the rehearsal chain mining.

## Definite vs ambiguous money failures (U-56)

Ambiguous send failures (timeout/EOF/reset) latch the order and raise a high
alert; automatic retry is disabled until an operator reconciles. DEFINITE
failures (daemon rejection, insufficient funds) leave the order in escrow and
the hourly cron retries. Those used to log only; they now raise one unacked
alert per order (alertOnce), which re-arms after an operator acknowledges it.
Check /admin/alerts for 'refund send failed' — a persistently stuck refund shows
as a single unacked row, not a flood.


## Mainnet cutover runbook (U-205)

The rehearsal daemon is a PRIVATE OFFLINE TESTNET (`--offline --fixed-difficulty 1
--start-mining`), so it has no peers by design. Mainnet is a different animal.

**Measured, not assumed:** Monero cannot sync via *hidden services*, but it CAN sync to
IPv4 peers through a SOCKS proxy. Through the Whonix Gateway's `10.152.152.10:9050`:
control CONNECTED, Monero P2P **18080 6/6**, RPC 18081 4/4. Tor runs once, on the
Gateway — this is the application-proxy pattern, **not** Tor-over-Tor. No extra VM and
no clearnet host is required.

Order of operations:

1. **Ceremony (offline, operator):** create the mainnet wallet, record the seed offline,
   note the primary address. Nothing in this repo generates or handles mainnet keys.
2. Put the wallet file where `XMR_WALLET_NAME` points, and set `.env`:
   `XMR_WALLET_NAME=<new>`, `XMR_CONFIRMATIONS_REQUIRED=10` (or higher),
   `TOR_SOCKS=10.152.152.10:9050`.
3. `bash scripts/mainnet_preflight.sh` — it refuses on any blocker.
4. `docker compose -f docker-compose.yml -f docker-compose.mainnet.yml up -d`
   (**no** `--profile rehearsal`).
5. Watch sync: `get_info` on 18089 must show `nettype: mainnet`,
   `outgoing_connections_count > 0`, and `height` climbing toward the network tip.
   A SOCKS CONNECT alone is NOT proof of sync. Expect hours to a day+ over Tor.
6. Only once synced: fund the wallet, then re-run the money-path rehearsals.

Residual privacy notes (from Monero's ANONYMITY_NETWORKS): keep the clock accurate
(peer timestamps can link onion and IPv4), keep the daemon running continuously
(intermittent syncing is fingerprintable), and expect some stream-reuse leakage.
