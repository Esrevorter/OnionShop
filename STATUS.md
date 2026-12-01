
## Testnet rehearsal (clean rewrite, payer-verified)

| escrow wallet | OK | 9vAT5QTxbQ3dW8dz... |
| payer wallet | OK | A2oRoKDoW37687Fg... |
| payer funded | OK | unlocked=3528000000000 |
| buyer login | OK | ok |
| product | OK | /product/58bdbc86-aaf9-4ace-86f0-17e571f44989 |
| checkout | OK | 200 |
| pay page | OK | 200 |
| invoice | OK | 733333000000 piconero -> BcdJx83eS8qMvyDd... |
| mining active | OK | height=73324 |
| payer broadcast | OK | b835acc0cd2ed845 |
| payer records spend | OK | THIS is the assertion that catches misrouting |
| payer conf>=4 | OK | conf=199 |
| poller -> in_escrow | OK | status=in_escrow |
| vendor login | OK | ok |
| shipped | OK |  |
| released | **FAIL** |  |

## Ledger UUID type inference fixed (root cause)
PostEscrowRelease/PostEscrowRefund built idempotency keys with cast($2 as text) but passed $2 bare into the uuid order_id column; Postgres inferred text from first use and rejected every insert (SQLSTATE 42804). All release/refund credits now cast explicitly. Combined with credit-before-state and surfaced errors, escrow accounting is verifiable end to end.
