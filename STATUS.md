
## Testnet rehearsal (clean rewrite, payer-verified)

| escrow wallet | OK | 9vAT5QTxbQ3dW8dz... |
| payer wallet | OK | A2oRoKDoW37687Fg... |
| payer funded | OK | unlocked=2792000000000 |
| buyer login | OK | ok |
| product | OK | /product/58bdbc86-aaf9-4ace-86f0-17e571f44989 |
| checkout | OK | 200 |
| pay page | OK | 200 |
| invoice | OK | 733333000000 piconero -> BgJvfdSzFUz7rm55... |
| mining active | OK | height=76511 |
| payer broadcast | OK | cd6266976dd72f7e |
| payer records spend | OK | THIS is the assertion that catches misrouting |
| payer conf>=4 | OK | conf=119 |
| poller -> in_escrow | OK | status=in_escrow |
| vendor login | OK | ok |
| shipped | OK |  |
| released | OK |  |
| vendor ledger credited | OK | 1466666000000 piconero |
| withdrawal requested | **FAIL** |  |

## Withdrawal request field mismatch fixed
page_wallet.html posts amount_xmr but handleWithdrawSubmit read amount_piconero, so every withdrawal request failed validation (422). Handler now accepts amount_xmr (fallback amount_piconero), rejects non-positive amounts, and enforces available balance (ledger balance less pending/approved withdrawals). Payout executes only on status=paid; rehearsal now approves then pays and asserts tx_hash plus the vendor ledger debit.
