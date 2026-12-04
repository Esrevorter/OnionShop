# Order-flow message voice

Current copy is functional but reads like a status printer. Proposed voice: plain,
warm, specific — says what happened, what it means for the reader, and what (if
anything) they should do next. Placeholders below map to the existing format args.

## Current literals (from notify source)

```
(see dump above)
```

## Proposed copy per event

### paid

Good news — your payment landed and order {order} is now in escrow. The vendor has been asked to ship; you'll hear from us the moment it moves.

### shipped

Your order {order} is on its way. The vendor marked it shipped{tracking}. Take a look when it arrives, then release payment from the order page.

### released

Done — payment for order {order} has been released to the vendor. Thanks for keeping it smooth; a short review helps other buyers if you have a minute.

### cancelled

Order {order} was cancelled{reason}. Nothing was charged beyond what already arrived; anything paid is on its way back to your refund address.

### overpaid

We received more than order {order} asked for. The extra {amount} is being returned to your refund address automatically — no action needed from you.

### underpaid

Order {order} is a little short: we received {amount} of the expected total. Top up the difference or contact the vendor; the order stays on hold until then.

### refunded

Your refund for order {order} ({amount}) is on its way back to the address you gave us. It can take a few confirmations to show up.

### overpay_refund

Small excess on order {order} noted. We've added {amount} to your refund balance and will return it together with the next excess, to avoid eating fees on tiny amounts.

### withdrawal_requested

Withdrawal request received for {amount}. An operator will review it shortly; you'll see the transaction hash here once it's sent.

### withdrawal_paid

Your withdrawal of {amount} has been sent. Transaction: {tx}. Thanks for your patience.

### dispute_opened

A dispute was opened on order {order}. The vendor has been notified and an operator will look at both sides; keep any relevant messages in the order thread.

### review_received

Thanks — your review is live on the vendor's page. It helps the next buyer decide.

## Rules

- Lead with the fact that matters to THIS recipient (buyer vs vendor vs operator).
- Name the order and the amount; never make the reader guess which order.
- One next step, stated as an invitation, not an instruction manual.
- No 'Dear user', no 'please be informed', no bare status codes.
- Vendor copies mirror buyer copies but speak to shipping/payout, not receiving.
