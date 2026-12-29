-- The tags and registry entries that the mods on each server's volume define, by folder, which the proxy sends to clients that need them.
CREATE TABLE server_mod_tags (
  server_name text PRIMARY KEY REFERENCES servers(name) ON DELETE CASCADE,
  tags        jsonb NOT NULL,
  read_at     timestamptz NOT NULL
);
