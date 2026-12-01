
## Testnet rehearsal (clean rewrite, payer-verified)

| escrow wallet | OK | 9vAT5QTxbQ3dW8dz... |
| payer wallet | OK | A2oRoKDoW37687Fg... |
| payer funded | OK | unlocked=5000000000000 |
| buyer login | OK | ok |
| product | OK | /product/58bdbc86-aaf9-4ace-86f0-17e571f44989 |
| checkout | OK | 200 |
| pay page | OK | 200 |
| invoice | OK | 733333000000 piconero -> BaHapubEXuB1Cnf7... |
| mining active | OK | height=57572 |
| payer broadcast | OK | 6dd4b7e7acff5f1c |
| payer records spend | OK | THIS is the assertion that catches misrouting |
| payer conf>=4 | OK | conf=134 |
| poller -> in_escrow | OK | status=in_escrow |
| vendor login | OK | ok |
| shipped | OK |  |
| released | OK |  |
| vendor ledger credited | **FAIL** | 0 piconero |

## Release credit integrity fixed
handleOrderRelease flipped status to 'released' and discarded PostEscrowRelease's error, so a failed ledger post left the vendor uncredited (rehearsal observed 0 piconero). Now the credit is posted BEFORE the state flip and its error aborts the request (idempotent keys make retry safe). Missing escrow/vendor accounts created and balanced release pairs backfilled for historical released orders.
