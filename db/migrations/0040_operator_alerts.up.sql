-- U-27: operator-visible alert queue. ALERT:/MONEY INVARIANT lines were stdout-only.
CREATE TABLE IF NOT EXISTS operator_alerts (
  id bigserial PRIMARY KEY,
  severity text NOT NULL CHECK (severity IN ('info','high','critical')),
  kind text NOT NULL,
  message text NOT NULL,
  dedupe_key text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  acked_by uuid,
  acked_at timestamptz
);
CREATE INDEX IF NOT EXISTS operator_alerts_open_idx ON operator_alerts (created_at DESC) WHERE acked_at IS NULL;
