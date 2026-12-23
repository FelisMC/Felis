-- A challenge without a user answers a passkey sign-in for an address that has no passkey.
ALTER TABLE webauthn_challenges ALTER COLUMN user_id DROP NOT NULL;
