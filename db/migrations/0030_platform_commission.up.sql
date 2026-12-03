-- Per-sale platform commission. The rate is LOCKED on each order at checkout so
-- changing the setting never retroactively alters what an in-flight vendor gets.
-- Existing orders default to 0 (grandfathered).
ALTER TABLE orders ADD COLUMN IF NOT EXISTS platform_fee_bps integer NOT NULL DEFAULT 0;

-- Revenue account, reusing an existing kind so no constraint is guessed.
INSERT INTO accounts (name, kind)
SELECT 'platform_fee', (SELECT kind FROM accounts WHERE name='escrow' LIMIT 1)
WHERE NOT EXISTS (SELECT 1 FROM accounts WHERE name='platform_fee');

INSERT INTO site_settings (key, value, updated_at) VALUES ('platform_fee_bps','100',now())
ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now();
INSERT INTO site_settings (key, value, updated_at) VALUES ('vendor_fee_usd_cents','60000',now())
ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now();
