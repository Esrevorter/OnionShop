-- U-141: daily LOSS BUDGET across ALL outbound money. Unlike the velocity threshold
-- (a share of the hot wallet, payouts only), this is an absolute 24h ceiling on what
-- may leave the wallet. Refunds and overpay/dust are NOT held, but they CONSUME the
-- budget, which is what makes it a budget rather than a second payout cap.
INSERT INTO site_settings (key, value, updated_at)
VALUES ('withdraw_daily_budget_piconero', '10000000000000', now())
ON CONFLICT (key) DO NOTHING;
