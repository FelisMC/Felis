-- The reaper reads here when a world last changed, so its database role needs no access to the audit log.
CREATE VIEW world_changes AS
SELECT server_name, max(created_at) AS changed_at
FROM audit_logs
WHERE (action LIKE 'file.%' AND action <> 'file.download')
   OR action IN ('backup.restore', 'config.paper-global.patch', 'console.command', 'console.command.uncertain', 'server.software')
GROUP BY server_name;
