-- Drops the 0003 password columns for good, so no legacy password can authenticate again.
ALTER TABLE users
  DROP COLUMN password_hash,
  DROP COLUMN must_change_password;
