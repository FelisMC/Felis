-- Holds an authenticator's replacement until its first code is confirmed; the enabled secret keeps signing in meanwhile.

ALTER TABLE user_totp
  ADD COLUMN next_secret_enc bytea,
  ADD COLUMN next_created_at timestamptz;
