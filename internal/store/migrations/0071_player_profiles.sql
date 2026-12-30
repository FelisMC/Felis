-- The in-game name and skin of every player at the latest login; skin_url is empty for a player without a skin of their own.
CREATE TABLE player_profiles (
  mc_uuid uuid PRIMARY KEY,
  game_name text NOT NULL,
  skin_url text NOT NULL,
  seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX player_profiles_game_name ON player_profiles (lower(game_name));
