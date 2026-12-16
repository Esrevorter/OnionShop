-- U-190: mark that a payout was ATTEMPTED, so the drain cron retries only payouts an
-- admin already tried to pay. Without this the drain would pay every 'approved' row
-- and silently collapse the admin's approved -> paid decision into one step.
-- The stamp is written BEFORE the send and is NOT cleared by the claim revert, so a
-- crash mid-broadcast still leaves the row retryable.
ALTER TABLE withdrawals ADD COLUMN IF NOT EXISTS payout_attempted_at timestamptz;
CREATE INDEX IF NOT EXISTS withdrawals_drain_idx
  ON withdrawals (payout_attempted_at)
  WHERE status = 'approved' AND payout_attempted_at IS NOT NULL;
