-- The in-game name at the player's latest login; NULL until the player logs in again.
ALTER TABLE account_links ADD COLUMN player_name text;
