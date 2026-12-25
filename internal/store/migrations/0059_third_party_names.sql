-- The in-game name each third-party player was last given, kept while a lookup that decides it fails.
CREATE TABLE third_party_names (
  mc_uuid uuid PRIMARY KEY,
  profile_name text NOT NULL,
  game_name text NOT NULL,
  sources_revision text NOT NULL,
  decided_at timestamptz NOT NULL DEFAULT now()
);
