-- 0032_fix_platform_fee_kind.up.sql
-- The commission account must be 'revenue', not 'asset'. Migration 0030
-- copied the kind from 'escrow' rather than using the explicit literal,
-- which left the fee account classified as an asset on fresh installs.
UPDATE accounts SET kind = 'revenue' WHERE name = 'platform_fee' AND kind != 'revenue';
