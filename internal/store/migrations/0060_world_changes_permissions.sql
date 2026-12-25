-- Permission and group edits count as world changes, because LuckPerms stores them on the server's volume by default.
CREATE OR REPLACE VIEW world_changes AS
SELECT split_part(server_name, ':', 1) AS server_name, max(created_at) AS changed_at
FROM audit_logs
WHERE (action LIKE 'file.%' AND action <> 'file.download')
   OR action LIKE 'access.whitelist.%'
   OR action LIKE 'access.ban.%'
   OR action LIKE 'access.permission.%'
   OR action LIKE 'access.group.%'
   OR action IN ('backup.restore', 'config.paper-global.patch', 'console.command', 'console.command.uncertain', 'server.software')
GROUP BY split_part(server_name, ':', 1);
