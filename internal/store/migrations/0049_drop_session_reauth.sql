-- Drop the unused recent-verification timestamp from sessions.
ALTER TABLE sessions DROP COLUMN reauth_at;
