-- 0034_overpay_beneficiary.up.sql
ALTER TABLE overpay_refunds ADD COLUMN IF NOT EXISTS beneficiary_kind TEXT NOT NULL DEFAULT 'buyer';
ALTER TABLE overpay_refunds ADD COLUMN IF NOT EXISTS beneficiary_id UUID;
CREATE INDEX IF NOT EXISTS overpay_refunds_beneficiary_idx ON overpay_refunds(beneficiary_kind, beneficiary_id, address);
