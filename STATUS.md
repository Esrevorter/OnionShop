
## Final paced re-audit

| auth | buyer login | OK | ok |
| spider | buyer dead links | OK | [] |
| spider | buyer error banners | OK | [] |
| spider | buyer rate-limit (info) | OK | 0 x 429 expected |
| auth | vendor login | OK | ok |
| spider | vendor dead links | OK | [] |
| spider | vendor error banners | OK | [] |
| spider | vendor rate-limit (info) | OK | 0 x 429 expected |
| auth | admin login | OK | ok |
| spider | admin dead links | OK | [] |
| spider | admin error banners | **FAIL** | [('/vendor/products', 'no approved vendor profile on this account')] |
| spider | admin rate-limit (info) | OK | 0 x 429 expected |
| auth | mod login | OK | ok |
| spider | mod dead links | OK | [] |
| spider | mod error banners | OK | [] |
| spider | mod rate-limit (info) | OK | 0 x 429 expected |
| auth | buyer login | OK | ok |
| checkout | place order | **FAIL** | Insufficient stock for Demo listing. Please reduce quantity. |
| orders | buyer detail | OK | 200 |
| orders | dispute guarded pre-escrow | **FAIL** |  |
| reviews | clean | OK |  |
| tickets | create | OK |  |
| messages | reply | OK |  |
| auth | vendor login | OK | ok |
| vendor | detail | OK | 200 |
| vendor | withdraw form | OK |  |
| auth | admin login | OK | ok |
| admin | /admin/orders | OK | 200 |
| admin | /admin/tickets/ | OK | 200 |
| admin | /admin/withdrawals | OK | 200 |
| infra | unhealthy containers | **FAIL** | onionshop-monerod-1 |

### Open failures

- [spider] admin error banners — [('/vendor/products', 'no approved vendor profile on this account')]
- [checkout] place order — Insufficient stock for Demo listing. Please reduce quantity.
- [orders] dispute guarded pre-escrow — 
- [infra] unhealthy containers — onionshop-monerod-1

## Dedicated payment page
/orders/{id}/pay: server-computed 12h countdown, outstanding piconero (invoice minus observed paid), copy-select subaddress, payment reference, status badge, 30s meta-refresh (no JS). Linked from the order payment block. Rehearsal shipping radios now override empty form values.

## Spider fixes re-applied + monerod healthcheck
Six fixes re-applied idempotently (lost to a reverted run); monerod recreated with bash-based healthcheck (dash lacks /dev/tcp); health=starting. Offline-mode Dandelion++ relay warnings are benign: txs enter the local pool and are confirmed by our own mining.

## Payment detection root cause (production-relevant)
get_transfers was unbounded (in:true, filter_by_height:false) with a 10s http.Client timeout. After ~52k mined blocks the escrow wallet held tens of thousands of coinbase in-transfers; the response body exceeded the timeout and the poller logged 'decode response: context deadline exceeded', silently blinding detection. Fixed: queries scoped to the order's subaddress index (resolved via get_address, cached) and timeout raised to 60s. Rehearsal mining is now bounded (start/stop) instead of continuous.
