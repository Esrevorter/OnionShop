-- U-67: these objects existed ONLY in the long-lived dev database. The migration
-- chain never created them, so a fresh install could not authenticate at all:
-- qAuthUserByUsername selects COALESCE(totp_secret,''), COALESCE(totp_enabled,false)
-- and COALESCE(backup_codes,''), and the fresh-chain query failed with
-- 'column "totp_secret" does not exist'. vendor_stats_store.go reads/writes
-- site_stats, which was likewise absent. Definitions are copied from live
-- introspection, not invented. Applied history is left immutable; this is a NEW
-- migration so existing databases converge too (every statement is guarded).
ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_secret  text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_enabled boolean DEFAULT false;
ALTER TABLE users ADD COLUMN IF NOT EXISTS backup_codes text;

CREATE TABLE IF NOT EXISTS site_stats (
    day       date    NOT NULL,
    vendor_id uuid    NOT NULL REFERENCES vendors(id) ON DELETE CASCADE,
    metric    text    NOT NULL,
    count     integer NOT NULL DEFAULT 0,
    CONSTRAINT site_stats_pkey PRIMARY KEY (day, vendor_id, metric),
    CONSTRAINT site_stats_metric_check CHECK (metric IN ('shop_views','product_views'))
);

GRANT SELECT, INSERT, DELETE, UPDATE ON site_stats TO onionshop_app;
