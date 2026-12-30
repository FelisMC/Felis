-- How much a key may do; keys made before this keep all of it.
ALTER TABLE api_tokens ADD COLUMN scope text NOT NULL DEFAULT 'full' CHECK (scope IN ('read', 'operate', 'full'));
ALTER TABLE api_tokens ALTER COLUMN scope SET DEFAULT 'read';

-- An application that a user signed in to act for them; its api_tokens row holds the access token in use.
CREATE TABLE oauth_grants (
  token_id           text PRIMARY KEY REFERENCES api_tokens(id) ON DELETE CASCADE,
  client_id          text NOT NULL,
  redirect_uri       text NOT NULL,
  code_challenge     text NOT NULL,
  code_hash          text NOT NULL UNIQUE,
  code_expires_at    timestamptz NOT NULL,
  code_used_at       timestamptz,
  access_expires_at  timestamptz,
  refresh_hash       text UNIQUE,
  spent_refresh_hash text UNIQUE,
  refreshed_at       timestamptz
);

-- Changes that a key asked for and that run once its owner approves them; body_sealed is encrypted and dropped once decided.
CREATE TABLE approval_requests (
  id            text PRIMARY KEY,
  user_id       text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_id      text NOT NULL REFERENCES api_tokens(id) ON DELETE CASCADE,
  method        text NOT NULL,
  route         text NOT NULL,
  path          text NOT NULL,
  request_hash  text NOT NULL,
  body_sealed   bytea,
  status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed', 'denied')),
  result_status integer,
  result_code   text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now(),
  expires_at    timestamptz NOT NULL,
  decided_at    timestamptz
);
CREATE INDEX approval_requests_user ON approval_requests (user_id, created_at DESC);
