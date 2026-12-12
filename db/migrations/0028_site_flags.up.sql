-- Durable site-wide flags. Redis is deliberately persistence-free, so
-- maintenance state lives in Postgres and is cached in memory.
CREATE TABLE IF NOT EXISTS site_flags (
    key text PRIMARY KEY,
    value text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
