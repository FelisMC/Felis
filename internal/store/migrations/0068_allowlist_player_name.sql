-- The in-game name at the player's latest join; NULL until the player joins again.
ALTER TABLE server_allowlist ADD COLUMN player_name text;
