-- Idempotency at the database level: PostEscrowRelease/PostEscrowRefund
-- rely on ON CONFLICT (idempotency_key); without a unique constraint that
-- statement is invalid and every release/refund ledger post failed.
CREATE UNIQUE INDEX IF NOT EXISTS ledger_entries_idempotency_key_uq
    ON ledger_entries (idempotency_key);
