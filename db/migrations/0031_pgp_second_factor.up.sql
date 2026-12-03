-- PGP decrypt-based second factor. Server stores only a PUBLIC key; the challenge
-- nonce lives transiently in the session, never as a durable shared secret.
-- Works with encryption-only keys, so vendors need no new key. Nobody had TOTP
-- enabled, so there is no factor migration.
ALTER TABLE users ADD COLUMN IF NOT EXISTS pgp_2fa_enabled boolean NOT NULL DEFAULT false;
