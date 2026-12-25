ALTER TABLE servers
  -- idle_notice_at starts the notice period of an idle world.
  ADD COLUMN idle_notice_at timestamptz,
  -- restored_* name the backup a world was last replaced with.
  ADD COLUMN restored_backup_id text,
  ADD COLUMN restored_at timestamptz,
  -- removal_started_at marks the point after which a removal cannot be cancelled.
  ADD COLUMN removal_started_at timestamptz;

-- Retention leaves a backup alone until held_until, so an accepted restore still finds it.
ALTER TABLE world_backups ADD COLUMN held_until timestamptz;

-- File actions are audited under server:path, so a world's changes are found by the part before the colon.
CREATE OR REPLACE VIEW world_changes AS
SELECT split_part(server_name, ':', 1) AS server_name, max(created_at) AS changed_at
FROM audit_logs
WHERE (action LIKE 'file.%' AND action <> 'file.download')
   OR action IN ('backup.restore', 'config.paper-global.patch', 'console.command', 'console.command.uncertain', 'server.software')
GROUP BY split_part(server_name, ':', 1);
CREATE INDEX audit_logs_server_idx ON audit_logs (split_part(server_name, ':', 1), created_at DESC);

-- One row that lets the reaper notice a long absence or a changed clock; until hold_until it expires backups as of hold_as_of.
CREATE TABLE reaper_state (
  only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
  last_run_at timestamptz NOT NULL,
  hold_until timestamptz,
  hold_as_of timestamptz
);
-- The very first run compares its clock too.
INSERT INTO reaper_state (last_run_at) VALUES (now());
