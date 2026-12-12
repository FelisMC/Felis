-- author_id is the account that last saved a schedule; its schedules stop when it loses access to the server.
ALTER TABLE server_schedules ADD COLUMN author_id text REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX server_schedules_author ON server_schedules (author_id) WHERE author_id IS NOT NULL;
UPDATE server_schedules s SET author_id = u.id
FROM users u
WHERE u.deleted_at IS NULL AND s.created_by IN (u.id, u.username, u.email);
