-- Records the WebAuthn domain each passkey was registered for; felis api fills the rows that predate the column when it starts.

ALTER TABLE webauthn_credentials
  ADD COLUMN domain text NOT NULL DEFAULT '';
