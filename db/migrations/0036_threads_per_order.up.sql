-- 0036_threads_per_order.up.sql
DROP INDEX IF EXISTS threads_pair_idx;
CREATE UNIQUE INDEX IF NOT EXISTS threads_pair_order_idx ON threads (participant_a, participant_b, COALESCE(order_ref, '00000000-0000-0000-0000-000000000000'::uuid));
