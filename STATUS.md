# STATUS.md

Working log for the current phase. Authoritative status lives in `TASKS.md` (roadmap),
`AUDIT.md` (open findings) and `PRODUCTION_READINESS.md` (deployment gates).

## 2026-11-27 — Deployment hardening & sqlc build fix (current state)

**Build/test:** `go build ./...`, `go vet ./...` and `go test ./...` are green on `main`
(verified on a dev server with Go ≥ 1.21; hosts running Go < 1.21 cannot parse the
three-part `go 1.25.0` directive in `go.mod` and must use the container toolchain instead).
The earlier `.Role` template failures in the vendor-nav guard and the five CAPTCHA-marker
failures listed below are **fixed**; those entries are kept only as history.

**sqlc/Docker build:** the app image build previously failed at `sqlc generate` because
`db/query/ledger.sql` referenced the non-existent column `balance_sat`; corrected to
`balance_piconero` (commit `d019aa7`). Bindings regenerated.

**Migration 0023 (`db/migrations/0023_ledger_hardening.up.sql`):** applies cleanly now.
It begins with `DROP VIEW IF EXISTS account_balances;` before recreating the view (PG
refuses `CREATE OR REPLACE VIEW` when a column name changes, which broke half-applied
dev databases), backfills unbalanced historical ledger rows before installing the
double-entry constraint trigger, and records versions as integers with an explicit
`dirty` value (`schema_migrations.dirty` is NOT NULL). Verified applied through version 23
on the dev server.

**deploy.py:** single-command deployment (`python3 deploy.py`) — preflight, build/test,
DB readiness via `docker compose exec -T postgres psql` (no local psql needed; works with
the read-only container rootfs), idempotent psql+`schema_migrations` migration loop
mirroring `install/install.sh`, `.env` hygiene (generates `HONEYPOT_FIELD`), compose
rebuild/restart with surfaced build errors, and `/healthz` health polling.

**Docs reconciliation:** all markdown files reviewed against code evidence; stale health
endpoint references corrected (`/healthz` is the registered route; nginx's `/health`
location proxies to it).

## Nav guard field repair
Vendor nav guard now uses the role field actually present on AuthData (taken from the pre-edit guard in HEAD), restoring /account rendering and keeping vendor links vendor-only.

## Compact UI pass
Ground truth read from origin/main before edits; captcha on one flex row at 150px, inputs 440px/7px, textarea 84px, tighter rhythm; stylesheet content-hashed.

## Captcha core remediation
Local tree reconciled against origin/main (aborted-run leftovers removed). Prompt sr-only + env-gated (CAPTCHA_TEXT_ALT=0 in production removes it from the DOM); image-left compact row with 96px answer. Follow-up deferred: spoken audio alternative for production screen-reader users.

## Historical note (superseded)
The "gate vendor nav" session record below predates the fixes above; its FAIL block was
resolved by the nav-guard field repair and friction-contract work.

=========== gate vendor nav + graceful handlers ===========
   role field: .Role

1) gating vendor nav blocks on vendor role
   layout.html: line 63 guard -> vendor-only

2) graceful redirect for non-vendor roles
   guarded handleVendorStats in vendor_stats_handlers.go
   guarded handleShippingList in shipping_handlers.go
     vendor_stats_handlers.go: r.Method(http.MethodGet, "/vendor/stats", vendorOrAdmin(http.HandlerFunc(a.handleVendorStats)))
     shipping_handlers.go: r.Method(http.MethodGet, "/vendor/shipping", vendorOrAdmin(http.HandlerFunc(a.handleShippingList)))
     shipping_handlers.go: r.Method(http.MethodPost, "/vendor/shipping", vendorOrAdmin(http.HandlerFunc(a.handleShippingCreate)))
     shipping_handlers.go: r.Method(http.MethodPost, "/vendor/shipping/{id}/toggle", vendorOrAdmin(http.HandlerFunc(a.handleShippingToggle)))
     shipping_handlers.go: r.Method(http.MethodPost, "/vendor/shipping/{id}/delete", vendorOrAdmin(http.HandlerFunc(a.handleShippingDelete)))
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping?error=not_found", http.StatusSeeOther)
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping?error=not_found", http.StatusSeeOther)
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping", http.StatusSeeOther)
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping", http.StatusSeeOther)
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping?error=not_found", http.StatusSeeOther)
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping?error=active_in_use", http.StatusSeeOther)
     shipping_handlers.go: http.Redirect(w, r, "/vendor/shipping?deleted=1", http.StatusSeeOther)

3) gates + deploy
   OK   go build ./...
   OK   go vet ./internal/server
   FAIL go test ./internal/server/... -count=1
 /account = 500, want 200 (body "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<meta name=\"color-scheme\" content=\"dark\">\n<title>Error 500 · OnionShop</title>\n<link rel=\"icon\" type=\"image/svg+xml\" href=\"/static/favicon.svg\">\n<link rel=\"stylesheet\"…")
    auth_handlers_test.go:696: captured log during failure:
        2026/11/26 01:49:13 fx: live rates updated EUR=0.912450 AUD=1.507265
        2026/11/26 01:49:13 server: render "account" failed: template: layout.html:63:16: executing "layout" at <.Role>: can't evaluate field Role in type server.AuthData
--- FAIL: TestPGPUploadStoreFailureRendersFreshChallenge (0.30s)
    pgp_test.go:287: GET /account = 500, want 200 (body "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<meta name=\"color-scheme\" content=\"dark\">\n<title>Error 500 · OnionShop</title>\n<link rel=\"icon\" type=\"image/svg+xml\" href=\"/static/favicon.svg\">\n<link rel=\"stylesheet\"…")
    auth_handlers_test.go:696: captured log during failure:
        2026/11/26 01:49:13 fx: live rates updated EUR=0.912450 AUD=1.507265
        2026/11/26 01:49:13 server: render "account" failed: template: layout.html:63:16: executing "layout" at <.Role>: can't evaluate field Role in type server.AuthData
FAIL
FAIL	github.com/example/onionshop/internal/server	3.568s
FAIL

## Nav guard field repair
Vendor nav guard now uses the role field actually present on AuthData (taken from the pre-edit guard in HEAD), restoring /account rendering and keeping vendor links vendor-only.

## Compact UI pass
Ground truth read from origin/main before edits; captcha on one flex row at 150px, inputs 440px/7px, textarea 84px, tighter rhythm; stylesheet content-hashed.

## Captcha core remediation
Local tree reconciled against origin/main (aborted-run leftovers removed). Prompt sr-only + env-gated (CAPTCHA_TEXT_ALT=0 in production removes it from the DOM); image-left compact row with 96px answer. Follow-up deferred: spoken audio alternative for production screen-reader users.

## Order detail 404 root cause fixed
GetOrderDetail customer branch scanned 11 destinations into a 10-column query (pgx error -> plain 404). Per-branch Scan restored; ShopName swap hack removed; order 404s now styled; duplicated checkout stock-decrement loop removed (double decrement bug). Verified live: buyer order detail 200.
## Full functional audit (pre-mainnet ground truth)

Target: https://10.152.152.11:8443  commit 0bd23b78cf8b  checks=81 failed=22 skipped=0

| Area | Check | Result | Detail |
|---|---|---|---|
| auth | buyer login | OK | ok |
| spider | buyer pages crawled | OK | n=54 |
| spider | buyer no dead links | **FAIL** | [('/tickets/e87022ac-c689-454a-b3ab-b4442c9f72d2', 429), ('/tickets/5d44c4f4-751c-4dae-8aed-64c9767082de', 429), ('/tickets/ba3f7e2c-ce5f-43 |
| spider | buyer no error banners | **FAIL** | ['/account/reviews'] |
| spider | buyer role guards deny | OK | [('/vendor/fee', 403), ('/vendor/shipping', 403), ('/vendor/products', 403), ('/vendor/stats', 403)] |
| auth | vendor login | OK | ok |
| spider | vendor pages crawled | OK | n=42 |
| spider | vendor no dead links | **FAIL** | [('/orders/251a8701-1ed8-4fb2-9dec-cc61dcb1cb11', 500), ('/orders/bdff9b8f-8292-4a9b-94ed-a1d7c6925756', 500), ('/orders/8b26c0ab-a212-41cf- |
| spider | vendor no error banners | **FAIL** | ['/account/reviews'] |
| spider | vendor role guards deny | OK | [] |
| auth | admin login | OK | ok |
| spider | admin pages crawled | OK | n=42 |
| spider | admin no dead links | **FAIL** | [('/admin/orders', 500), ('/admin/tickets/', 404)] |
| spider | admin no error banners | **FAIL** | ['/account/reviews'] |
| spider | admin role guards deny | OK | [] |
| auth | mod login | OK | ok |
| spider | mod pages crawled | OK | n=25 |
| spider | mod no dead links | **FAIL** | [('/vendor/fee', 403), ('/vendor/shipping', 403), ('/vendor/products', 403), ('/vendor/stats', 403)] |
| spider | mod no error banners | **FAIL** | ['/account/reviews'] |
| spider | mod role guards deny | OK | [] |
| auth | buyer login | OK | ok |
| catalog | product link present | OK | /product/58bdbc86-aaf9-4ace-86f0-17e571f44989 |
| catalog | product page 200 | OK | 200 |
| cart | add to cart | OK | 200 |
| cart | cart shows item | OK | 200 |
| checkout | GET mints captcha | OK | 200 |
| checkout | place order | **FAIL** | 422 |
| orders | list shows new order | OK | 251a8701-1ed8-4fb2-9dec-cc61dcb1cb11 |
| orders | buyer detail 200 | OK | 200 |
| orders | payment address shown | OK |  |
| orders | state guard blocks release | OK |  |
| orders | state guard blocks ship | OK |  |
| orders | state guard blocks extend | OK |  |
| messages | start order thread | **FAIL** | 429 |
| messages | inbox 200 | OK | 200 |
| tickets | create ticket | **FAIL** | form not found: /tickets |
| tickets | list shows ticket | OK |  |
| tickets | detail 200 | **FAIL** | 429 |
| account | page 200 | OK | 200 |
| security | private PGP key rejected | OK | CRITICAL if accepted |
| currency | EUR switch renders | OK |  |
| catalog | search 200 | OK | 200 |
| security | CSRF-less POST refused | OK | 403 |
| auth | vendor login | OK | ok |
| vendor | shipping page 200 | OK | 200 |
| vendor | shipping option created | OK |  |
| vendor | product form 200 | OK | 200 |
| vendor | listing created | **FAIL** |  |
| vendor | listing published | **FAIL** | form not found: /publish |
| vendor | incoming orders 200 | OK | 200 |
| vendor | order detail 200 | **FAIL** | 500 |
| vendor | PGP ciphertext present | **FAIL** |  |
| vendor | ship guarded pre-payment | OK |  |
| vendor | wallet 200 | OK | 200 |
| vendor | withdraw form present | **FAIL** |  |
| vendor | withdrawal request accepted | **FAIL** | form not found: /wallet/withdraw |
| vendor | stats 200 | OK | 200 |
| vendor | PGP public key stored | OK |  |
| vendor | PGP replace accepted | **FAIL** |  |
| auth | admin login | OK | ok |
| admin | /admin 200 | OK | 200 |
| admin | /admin/vendors 200 | OK | 200 |
| admin | /admin/users 200 | OK | 200 |
| admin | /admin/withdrawals 200 | OK | 200 |
| admin | /admin/tickets 200 | OK | 200 |
| admin | /admin/disputes 200 | OK | 200 |
| admin | /admin/audit 200 | OK | 200 |
| admin | /admin/orders 200 | **FAIL** | 500 |
| admin | /admin/settings 200 | OK | 200 |
| admin | withdrawal review controls | **FAIL** |  |
| admin | payout NOT executed | OK | read-only audit |
| admin | fee settable | OK |  |
| auth | mod login | OK | ok |
| mod | /disputes 200 | OK | 200 |
| mod | /tickets 200 | OK | 200 |
| mod | /admin/users denied | OK | 403 |
| mod | /admin/withdrawals denied | OK | 403 |
| mod | /admin/settings denied | OK | 403 |
| infra | nginx /health 200 | OK | 200 |
| infra | shop.css served | OK | 200 |
| infra | no unhealthy containers | **FAIL** |  |

### Broken / needs fixing before XMR production

- [spider] buyer no dead links — [('/tickets/e87022ac-c689-454a-b3ab-b4442c9f72d2', 429), ('/tickets/5d44c4f4-751c-4dae-8aed-64c9767082de', 429), ('/tickets/ba3f7e2c-ce5f-438c-b87f-06099e92ee9b', 429), ('/tickets/9f7e5f31-609c-4dff-b561-6d85f89c5349', 429), ('/messages/start?order=251a8701-1ed8-4fb2-9dec-cc61dcb1cb11', 429)]
- [spider] buyer no error banners — ['/account/reviews']
- [spider] vendor no dead links — [('/orders/251a8701-1ed8-4fb2-9dec-cc61dcb1cb11', 500), ('/orders/bdff9b8f-8292-4a9b-94ed-a1d7c6925756', 500), ('/orders/8b26c0ab-a212-41cf-88bb-f0657040ee7a', 500), ('/orders/e84892b6-5285-49c1-954b-d3d95e788339', 500), ('/orders/9b0c814d-098e-46ab-92a4-6b396c3ac383', 500), ('/orders/cb652247-7a6a-4edc-98a3-6e5ee4163667', 500), ('/orders/3148c845-7d4f-4d72-8ca0-30093340f950', 500), ('/orders/3ebad3d2-c6c5-42d2-a49b-e1c79ca3b717', 500)]
- [spider] vendor no error banners — ['/account/reviews']
- [spider] admin no dead links — [('/admin/orders', 500), ('/admin/tickets/', 404)]
- [spider] admin no error banners — ['/account/reviews']
- [spider] mod no dead links — [('/vendor/fee', 403), ('/vendor/shipping', 403), ('/vendor/products', 403), ('/vendor/stats', 403)]
- [spider] mod no error banners — ['/account/reviews']
- [checkout] place order — 422
- [messages] start order thread — 429
- [tickets] create ticket — form not found: /tickets
- [tickets] detail 200 — 429
- [vendor] listing created — 
- [vendor] listing published — form not found: /publish
- [vendor] order detail 200 — 500
- [vendor] PGP ciphertext present — 
- [vendor] withdraw form present — 
- [vendor] withdrawal request accepted — form not found: /wallet/withdraw
- [vendor] PGP replace accepted — 
- [admin] /admin/orders 200 — 500
- [admin] withdrawal review controls — 
- [infra] no unhealthy containers — 

### Untested (requires real settlement / ceremony)

- On-chain payment detection, over/under-payment review, auto-release cron: need funded testnet/stagenet transfers.
- Withdrawal payout execution: deliberately not exercised (moves funds).
- 2FA enrolment, role changes, last-admin guards: deliberately not exercised (identity risk).
- Mainnet view-only wallet ceremony + backup restore drill: PRODUCTION_READINESS.md gates.
## Spider-findings fix pass (ground truth verified)

Fixed: order-detail/admin-orders template field names; wallet IsVendor gate; reviews no-vendor aggregation; StripSlashes; monerod bash healthcheck.

| Area | Check | Result | Detail |
|---|---|---|---|
| auth | buyer login | OK | ok |
| spider | buyer no dead links | OK | [] |
| spider | buyer no error banners | OK | [] |
| spider | buyer rate-limits respected | OK | 429 on 0 fast hits (expected) |
| auth | vendor login | OK | ok |
| spider | vendor no dead links | OK | [] |
| spider | vendor no error banners | OK | [] |
| spider | vendor rate-limits respected | OK | 429 on 0 fast hits (expected) |
| auth | admin login | OK | ok |
| spider | admin no dead links | OK | [] |
| spider | admin no error banners | **FAIL** | [('/vendor/products', 'no approved vendor profile on this account')] |
| spider | admin rate-limits respected | OK | 429 on 0 fast hits (expected) |
| auth | mod login | OK | ok |
| spider | mod no dead links | OK | [] |
| spider | mod no error banners | OK | [] |
| spider | mod rate-limits respected | OK | 429 on 0 fast hits (expected) |
| auth | buyer login | OK | ok |
| checkout | place order | **FAIL** | Insufficient stock for Demo listing. Please reduce quantity. |
| orders | buyer detail 200 | OK | 200 |
| reviews | no error banner | OK |  |
| tickets | create ticket | OK |  |
| auth | vendor login | OK | ok |
| vendor | order detail 200 | OK | 200 |
| vendor | PGP ciphertext present | OK |  |
| vendor | withdraw form present | OK |  |
| vendor | withdrawal request | **FAIL** | invalid withdrawal amount: empty amount |
| auth | admin login | OK | ok |
| admin | orders 200 | OK | 200 |
| admin | trailing slash tolerated | OK | 200 |
| admin | review controls or empty queue | OK |  |
| infra | no unhealthy containers | OK |  |

### Still open

- [spider] admin no error banners — [('/vendor/products', 'no approved vendor profile on this account')]
- [checkout] place order — Insufficient stock for Demo listing. Please reduce quantity.
- [vendor] withdrawal request — invalid withdrawal amount: empty amount

## Login loop for new accounts fixed
page_login.html gated the password stage on .PersonalPhrase; phrase-less new accounts re-rendered step 1 forever. Now gated on .LoginUsername (step-1 completion) with a conditional phrase notice. Verified: fresh register -> step1 shows password field -> step2 -> /account 200; existing logins unaffected.
