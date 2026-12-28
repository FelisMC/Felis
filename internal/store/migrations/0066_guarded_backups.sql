-- Only the platform Owner and the former owner reach a guarded backup: its server was protected until it was deleted.
ALTER TABLE world_backups ADD COLUMN guarded boolean NOT NULL DEFAULT false;
UPDATE world_backups b SET guarded = true
  FROM servers s
 WHERE s.name = b.server_name AND s.deleted_at IS NOT NULL AND s.protected;

-- A database restore replays this with an empty search_path.
CREATE FUNCTION felis_guard_backups()
RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  UPDATE world_backups SET guarded = true WHERE server_name = OLD.name AND NOT guarded;
  RETURN NULL;
END;
$$;

-- A new creation time means that another server took the row.
CREATE TRIGGER trg_servers_guard_backups
  AFTER UPDATE ON servers
  FOR EACH ROW
  WHEN (OLD.protected AND OLD.deleted_at IS NULL AND (NEW.deleted_at IS NOT NULL OR NEW.created_at <> OLD.created_at))
  EXECUTE FUNCTION felis_guard_backups();
