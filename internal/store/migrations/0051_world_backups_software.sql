-- The server software the world ran when it was archived; NULL for a server image or a backup taken before this column.
ALTER TABLE world_backups ADD COLUMN software jsonb;
