-- Runs before the replay: transaction-local settings outlive DROP OWNED, which drops temporary tables too.
DO $felis$
BEGIN
  IF to_regclass('public.servers') IS NULL THEN
    RETURN;
  END IF;
  PERFORM set_config('felis.live_servers',
    (SELECT coalesce(jsonb_agg(to_jsonb(s)), '[]')::text FROM public.servers s WHERE s.deleted_at IS NULL), true);
  PERFORM set_config('felis.aliases',
    (SELECT coalesce(jsonb_agg(to_jsonb(a)), '[]')::text FROM public.server_aliases a), true);
  PERFORM set_config('felis.world_backups',
    (SELECT coalesce(jsonb_agg(to_jsonb(b)), '[]')::text FROM public.world_backups b WHERE b.status = 'present'), true);
  PERFORM set_config('felis.gone_servers',
    (SELECT coalesce(jsonb_agg(s.name), '[]')::text FROM public.servers s WHERE s.deleted_at IS NOT NULL), true);
  PERFORM set_config('felis.gone_world_backups',
    (SELECT coalesce(jsonb_agg(jsonb_build_object('id', b.id, 'status', b.status, 'deleted_at', b.deleted_at)), '[]')::text
       FROM public.world_backups b WHERE b.status <> 'present'), true);
EXCEPTION WHEN OTHERS THEN
  RAISE WARNING 'the servers and world backups recorded before the restore could not be read, so only those of the backup are listed: %', SQLERRM;
END
$felis$;

DO $felis$
BEGIN
  IF to_regclass('public.servers') IS NULL THEN
    RETURN;
  END IF;
  PERFORM set_config('felis.server_allowlist', (SELECT coalesce(jsonb_agg(to_jsonb(p)), '[]')::text FROM public.server_allowlist p), true);
  PERFORM set_config('felis.server_collaborators', (SELECT coalesce(jsonb_agg(to_jsonb(c)), '[]')::text FROM public.server_collaborators c), true);
  PERFORM set_config('felis.server_schedules', (SELECT coalesce(jsonb_agg(to_jsonb(t) ORDER BY t.id), '[]')::text FROM public.server_schedules t), true);
EXCEPTION WHEN OTHERS THEN
  RAISE WARNING 'the schedules, collaborators and allowed players recorded before the restore could not be read, so servers created since the backup lose theirs: %', SQLERRM;
END
$felis$;
