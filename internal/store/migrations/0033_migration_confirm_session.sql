-- confirm_session is the token hash of the only session a migration step-up counts for.
ALTER TABLE account_migrations ADD COLUMN confirm_session text;
