-- 0024 added a unique index that duplicates the pre-existing UNIQUE
-- constraint ledger_entries_idempotency_key_key. Drop the redundant one.
DROP INDEX IF EXISTS ledger_entries_idempotency_key_uq;
