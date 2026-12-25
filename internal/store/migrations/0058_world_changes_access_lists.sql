-- The whitelist and the ban list are stored in the world, so editing them changes it.
CREATE OR REPLACE VIEW world_changes AS
SELECT split_part(server_name, ':', 1) AS server_name, max(created_at) AS changed_at
FROM audit_logs
WHERE (action LIKE 'file.%' AND action <> 'file.download')
   OR action LIKE 'access.whitelist.%'
   OR action LIKE 'access.ban.%'
   OR action IN ('backup.restore', 'config.paper-global.patch', 'console.command', 'console.command.uncertain', 'server.software')
GROUP BY split_part(server_name, ':', 1);
