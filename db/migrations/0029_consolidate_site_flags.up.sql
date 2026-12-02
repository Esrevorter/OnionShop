-- Consolidate the two flag tables. site_flags was introduced in 0028 for
-- maintenance mode; site_settings (older) already held vendor_fee_usd_cents.
-- A single key/value table is easier to audit and back up. Existing flags are
-- copied verbatim so no operator state is lost.
INSERT INTO site_settings (key, value, updated_at)
    SELECT key, value, updated_at FROM site_flags
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at;
DROP TABLE IF EXISTS site_flags;
