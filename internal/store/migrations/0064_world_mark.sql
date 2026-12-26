-- world_mark names the state of the world a reaper archive holds, whatever the host's clock said; an archive without one is never reused.
ALTER TABLE world_backups ADD COLUMN world_mark text;

CREATE OR REPLACE VIEW world_changes AS
SELECT split_part(server_name, ':', 1) AS server_name, max(created_at) AS changed_at, max(id) AS change_id
FROM audit_logs
WHERE (action LIKE 'file.%' AND action <> 'file.download')
   OR action LIKE 'access.whitelist.%'
   OR action LIKE 'access.ban.%'
   OR action LIKE 'access.permission.%'
   OR action LIKE 'access.group.%'
   OR action IN ('backup.restore', 'config.paper-global.patch', 'console.command', 'console.command.uncertain', 'server.software')
GROUP BY split_part(server_name, ':', 1);
