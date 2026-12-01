-- Checkout decrements stock; cancellation/expiry/refund must return it
-- exactly once. A per-order flag makes restoration idempotent across
-- cron retries, admin actions and buyer actions.
ALTER TABLE orders ADD COLUMN IF NOT EXISTS stock_restored boolean NOT NULL DEFAULT false;
