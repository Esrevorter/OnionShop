-- Per-user hides: clearing an inbox/list must never destroy ledger,
-- counterparty, or moderation evidence. Hides are viewer-scoped only.
CREATE TABLE IF NOT EXISTS order_hides (
    user_id uuid NOT NULL REFERENCES users(id),
    order_id uuid NOT NULL REFERENCES orders(id),
    hidden_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, order_id)
);
CREATE TABLE IF NOT EXISTS dispute_hides (
    user_id uuid NOT NULL REFERENCES users(id),
    dispute_id uuid NOT NULL REFERENCES disputes(id),
    hidden_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, dispute_id)
);
