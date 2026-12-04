-- 0035_payout_challenges.up.sql
CREATE TABLE IF NOT EXISTS payout_challenges (
    vendor_id  UUID PRIMARY KEY REFERENCES vendors(id),
    address    TEXT NOT NULL,
    plain      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL DEFAULT now() + interval '10 minutes'
);
