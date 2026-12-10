# Mainnet gate runbook

Automated: solvency on configured escrow wallet, connection-bound digest RPC auth,
full-chain testnet rehearsal with PGP harness (precise form/button targeting), overpay
auto + semi-auto, ledger balance, SAN/ports/swap preflight.

MANUAL before mainnet:
1. Airgapped view-only wallet ceremony (address + view key + restore height); spend key offline.
2. Peered STAGENET rehearsal (private testnet is a proxy).
3. Backup restore drill with OFFLINE age identity; verify counts/balances.
4. Tor Browser acceptance on clean profile vs real onion hostname (exact SAN, no bypass, PGP 2FA).
5. Host firewall / Whonix Gateway isolation; swap absent or LUKS-backed.

- Confirmations: mainnet refuses startup below 10 (`ConfirmationsRequired`); invalid env fails safe to 10 and alerts.
- Fresh clones: re-apply 0041 grants after the dump pipe; app sessions run as onionshop_app.
- Checkout fails closed without a fresh feed quote or operator rate; verify sidecar liveness before opening trade.
