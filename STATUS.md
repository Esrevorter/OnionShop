
## Testnet rehearsal (clean rewrite, payer-verified)

| escrow wallet | OK | 9vAT5QTxbQ3dW8dz... |
| payer wallet | OK | A2oRoKDoW37687Fg... |
| payer funded | OK | unlocked=4264000000000 |
| buyer login | OK | ok |
| product | OK | /product/58bdbc86-aaf9-4ace-86f0-17e571f44989 |
| checkout | OK | 200 |
| pay page | OK | 200 |
| invoice | OK | 733333000000 piconero -> Bb9sxoWwaNBTx11E... |
| mining active | OK | height=68855 |
| payer broadcast | OK | 61180c9243241dfe |
| payer records spend | OK | THIS is the assertion that catches misrouting |
| payer conf>=4 | OK | conf=279 |
| poller -> in_escrow | OK | status=in_escrow |
| vendor login | OK | ok |
| shipped | OK |  |
| released | **FAIL** |  |

## Ledger idempotency constraint added (migration 0024)
PostEscrowRelease/PostEscrowRefund use ON CONFLICT (idempotency_key) but no unique constraint existed, making those inserts invalid; releases left vendors uncredited. 0024 creates the unique index so idempotency is enforced at the DB level and retries are safe.
