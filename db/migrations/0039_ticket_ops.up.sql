-- U-16/U-18: operator claim + per-operator read state for support tickets.
ALTER TABLE tickets ADD COLUMN IF NOT EXISTS assigned_to uuid;
ALTER TABLE tickets ADD COLUMN IF NOT EXISTS claimed_at timestamptz;
CREATE TABLE IF NOT EXISTS ticket_reads (
  ticket_id uuid NOT NULL,
  user_id uuid NOT NULL,
  read_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (ticket_id, user_id)
);
