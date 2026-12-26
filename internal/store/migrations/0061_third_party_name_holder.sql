-- An in-game name stays with the first player who was given it, because servers without identity forwarding tell players apart by name.
DELETE FROM third_party_names newer
 USING third_party_names older
 WHERE lower(older.game_name) = lower(newer.game_name)
   AND older.mc_uuid <> newer.mc_uuid
   AND (older.decided_at, older.mc_uuid) < (newer.decided_at, newer.mc_uuid);
ALTER TABLE third_party_names DROP CONSTRAINT third_party_names_pkey;
CREATE UNIQUE INDEX third_party_names_game_name ON third_party_names (lower(game_name));
CREATE INDEX third_party_names_mc_uuid ON third_party_names (mc_uuid);
