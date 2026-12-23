-- Where an op.console sign-in started, shown to the in-game admin before they approve it.
ALTER TABLE op_login_requests
  ADD COLUMN client_ip text NOT NULL DEFAULT '',
  ADD COLUMN user_agent text NOT NULL DEFAULT '';
