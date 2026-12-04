-- 0033_overpay_refund_policy.up.sql
-- Option C overpayment refunds: obligations, per-address dust, vendor payout
-- address commitments, and operator-configurable policy defaults.
-- Idempotent: safe to apply now and again via the installer.

CREATE TABLE IF NOT EXISTS overpay_refunds (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    kind            TEXT NOT NULL CHECK (kind IN ('order','vendor_fee')),
    ref_id          UUID NOT NULL,
    vendor_id       UUID,
    address         TEXT NOT NULL,
    gross_piconero  BIGINT NOT NULL CHECK (gross_piconero > 0),
    fee_piconero    BIGINT NOT NULL DEFAULT 0,
    net_piconero    BIGINT NOT NULL DEFAULT 0,
    status          TEXT NOT NULL DEFAULT 'proposed'
                    CHECK (status IN ('accumulated','proposed','approved','broadcast','settled','failed','exception')),
    reason          TEXT NOT NULL DEFAULT '',
    tx_hash         TEXT,
    idempotency_key TEXT NOT NULL UNIQUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    settled_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS overpay_refunds_status_idx ON overpay_refunds(status);
CREATE UNIQUE INDEX IF NOT EXISTS overpay_refunds_ref_idx ON overpay_refunds(kind, ref_id);

CREATE TABLE IF NOT EXISTS overpay_dust (
    beneficiary_kind TEXT NOT NULL CHECK (beneficiary_kind IN ('buyer','vendor')),
    beneficiary_id   UUID NOT NULL,
    address          TEXT NOT NULL,
    balance_piconero BIGINT NOT NULL DEFAULT 0 CHECK (balance_piconero >= 0),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (beneficiary_kind, beneficiary_id, address)
);

CREATE TABLE IF NOT EXISTS vendor_payout_addresses (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    vendor_id    UUID NOT NULL REFERENCES vendors(id),
    address      TEXT NOT NULL,
    pgp_signature TEXT NOT NULL,
    verified     BOOLEAN NOT NULL DEFAULT false,
    committed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at   TIMESTAMPTZ,
    UNIQUE (vendor_id, address)
);

INSERT INTO site_settings (key, value, updated_at) VALUES
 ('overpay_refund_enabled','1',now()),
 ('overpay_refund_auto_cap_piconero','1000000000000',now()),
 ('overpay_refund_dust_min_piconero','5000000000',now()),
 ('overpay_refund_daily_cap_piconero','10000000000000',now()),
 ('overpay_refund_fee_margin_bps','12000',now()),
 ('overpay_refund_conf_tiers','[{"max_piconero":100000000000,"confirmations":3},{"max_piconero":1000000000000,"confirmations":5},{"max_piconero":10000000000000,"confirmations":10},{"max_piconero":0,"confirmations":20}]',now())
ON CONFLICT (key) DO NOTHING;
