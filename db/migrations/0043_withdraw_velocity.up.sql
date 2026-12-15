-- U-107: velocity hold for VENDOR PAYOUTS only. Columns are orthogonal to status so
-- withdrawals_status_check ('requested','approved','paid','rejected') and the
-- reserved-balance queries that sum ('requested','approved') are untouched, and the
-- two status-vocabulary pin tests stay valid.
ALTER TABLE withdrawals
  ADD COLUMN IF NOT EXISTS velocity_hold_at   TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS velocity_acked_by  UUID REFERENCES users(id),
  ADD COLUMN IF NOT EXISTS velocity_acked_at  TIMESTAMPTZ;

INSERT INTO site_settings (key, value, updated_at) VALUES
  ('withdraw_velocity_pct',        '10',   now()),
  ('withdraw_velocity_window_min', '1440', now())
ON CONFLICT (key) DO NOTHING;
