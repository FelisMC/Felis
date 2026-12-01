-- TOTP authenticator credentials (secret encrypted at rest) and default-closed Owner password fallback.
CREATE TABLE user_totp (
  user_id        text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret_enc     bytea NOT NULL,
  pending        boolean NOT NULL DEFAULT true,
  last_used_step bigint NOT NULL DEFAULT -1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  confirmed_at   timestamptz
);

ALTER TABLE users
  ADD COLUMN owner_password_hash text;
