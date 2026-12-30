-- Runs after the replay and before COMMIT, so the restored rows match the servers and archives that are there.
DO $felis$
DECLARE
  v_requests bigint;
  v_sets text;
BEGIN
  UPDATE public.sessions SET revoked_at = now() WHERE revoked_at IS NULL;
  UPDATE public.trusted_devices SET revoked_at = now() WHERE revoked_at IS NULL;
  UPDATE public.api_tokens SET revoked_at = now() WHERE revoked_at IS NULL;
  -- felis-api takes this for an unfinished switch of the lobby and puts the lobby in the state the restored settings name.
  INSERT INTO public.platform_settings (key, value) VALUES ('lobby_switch', '"2000-01-01T00:00:00Z"')
    ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();

  SELECT count(*) INTO v_requests FROM public.servers WHERE deleted_at IS NULL AND retire_requested_at IS NOT NULL;
  IF v_requests > 0 THEN
    RAISE WARNING '% open request(s) to delete or give up a server were withdrawn; make them again if they still apply', v_requests;
  END IF;
  -- The bundle of an older version lacks some of these columns.
  SELECT string_agg(format('%I = %s', v.col, v.val), ', ') INTO v_sets
    FROM (VALUES ('last_active_at', 'now()'), ('warned_3d_at', 'NULL'), ('warned_1d_at', 'NULL'), ('idle_notice_at', 'NULL'),
                 ('retire_requested_at', 'NULL'), ('retire_delete', 'false'), ('removal_started_at', 'NULL')) AS v (col, val)
    JOIN pg_catalog.pg_attribute a ON a.attrelid = 'public.servers'::regclass AND a.attname = v.col AND NOT a.attisdropped;
  EXECUTE 'UPDATE public.servers SET ' || v_sets || ' WHERE deleted_at IS NULL';
  UPDATE public.servers s SET owner_id = NULL, claimed_at = NULL, protected = true
   WHERE s.deleted_at IS NULL AND EXISTS (SELECT 1 FROM public.users u WHERE u.id = s.owner_id AND u.deleted_at IS NOT NULL);

  IF current_setting('felis.reconcile') = 'rebuild' THEN
    UPDATE public.world_backups SET expires_at = now() + interval '7 days'
     WHERE status = 'present' AND expires_at < now() + interval '7 days';
    -- felis-api takes only worlds restored after this date for worlds of the rebuilt host.
    INSERT INTO public.platform_settings (key, value, updated_at) VALUES ('host_rebuilt', 'true', clock_timestamp())
      ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at;
    RETURN;
  END IF;
  -- Without the rows of a damaged database, felis-api tells servers made since the backup by the dates of their objects.
  IF nullif(current_setting('felis.live_servers', true), '') IS NULL THEN
    INSERT INTO public.platform_settings (key, value) VALUES ('recovered_from', to_jsonb(current_setting('felis.bundle_time')))
      ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();
  END IF;
  UPDATE public.world_backups b SET status = (g.value ->> 'status')::public.backup_status, deleted_at = (g.value ->> 'deleted_at')::timestamptz
    FROM jsonb_array_elements(coalesce(nullif(current_setting('felis.gone_world_backups', true), ''), '[]')::jsonb) g
   WHERE b.id = g.value ->> 'id' AND b.status = 'present';
  UPDATE public.servers SET deleted_at = now(), owner_id = NULL
   WHERE deleted_at IS NULL
     AND name IN (SELECT jsonb_array_elements_text(coalesce(nullif(current_setting('felis.gone_servers', true), ''), '[]')::jsonb));
  DELETE FROM public.server_aliases a USING public.servers s WHERE s.name = a.server_name AND s.deleted_at IS NOT NULL;
  DELETE FROM public.server_allowlist a USING public.servers s WHERE s.name = a.server_name AND s.deleted_at IS NOT NULL;
END
$felis$;

-- The backup may date from before a server was protected and deleted; one of an older version lacks the column.
DO $felis$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid = 'public.world_backups'::regclass AND attname = 'guarded') THEN
    UPDATE public.world_backups b SET guarded = true
      FROM jsonb_array_elements(coalesce(nullif(current_setting('felis.world_backups', true), ''), '[]')::jsonb) e
     WHERE b.id = e.value ->> 'id' AND (e.value ->> 'guarded')::boolean;
  END IF;
END
$felis$;

DO $felis$
DECLARE
  v_backups jsonb := coalesce(nullif(current_setting('felis.world_backups', true), ''), '[]')::jsonb;
  v_cols text;
  v_here bigint;
BEGIN
  -- A world_mark counts audit entries, and those made since the backup are gone.
  SELECT jsonb_agg(e.value - 'world_mark') INTO v_backups FROM jsonb_array_elements(v_backups) e
   WHERE NOT EXISTS (SELECT 1 FROM public.world_backups b WHERE b.id = e.value ->> 'id');
  IF v_backups IS NULL THEN
    RETURN;
  END IF;
  IF current_setting('felis.reconcile') = 'rebuild' THEN
    -- An empty owner matches no server, so the rebuild restores none from a backup made on this host.
    SELECT jsonb_agg(CASE WHEN s.name IS NULL THEN e.value ELSE e.value || jsonb_build_object('former_owner', '',
             'expires_at', greatest((e.value ->> 'expires_at')::timestamptz, now() + interval '7 days')) END), count(s.name)
      INTO v_backups, v_here
      FROM jsonb_array_elements(v_backups) e
      LEFT JOIN public.servers s ON s.name = e.value ->> 'server_name' AND s.deleted_at IS NULL;
    IF v_here > 0 THEN
      RAISE WARNING '% world backup(s) made on this host stay in the list without an owner; the rebuild leaves them out, and the platform Owner can restore them by hand', v_here;
    END IF;
  END IF;
  SELECT string_agg(format('%I', a.attname), ', ') INTO v_cols FROM pg_catalog.pg_attribute a
   WHERE a.attrelid = 'public.world_backups'::regclass AND a.attnum > 0 AND NOT a.attisdropped AND (v_backups -> 0) ? a.attname::text;
  EXECUTE format('INSERT INTO public.world_backups (%1$s) SELECT %1$s FROM jsonb_populate_recordset(NULL::public.world_backups, $1)',
    v_cols) USING v_backups;
EXCEPTION WHEN OTHERS THEN
  RAISE WARNING 'the world backups made since the backup could not be kept in the list: %', SQLERRM;
END
$felis$;

DO $felis$
DECLARE
  v_rebuild boolean := current_setting('felis.reconcile') = 'rebuild';
  v_live jsonb := coalesce(nullif(current_setting('felis.live_servers', true), ''), '[]')::jsonb;
  v_aliases jsonb := coalesce(nullif(current_setting('felis.aliases', true), ''), '[]')::jsonb;
  v_new jsonb;
  v_names text[];
  v_cols text;
  v_sets text;
BEGIN
  -- A server whose account is missing stays protected, so that nobody can claim it.
  SELECT jsonb_agg(CASE
           WHEN e.value ->> 'owner_id' IS NULL
             OR EXISTS (SELECT 1 FROM public.users u WHERE u.id = e.value ->> 'owner_id' AND u.deleted_at IS NULL) THEN e.value
           ELSE e.value || '{"owner_id": null, "claimed_at": null, "protected": true}'::jsonb END),
         array_agg(e.value ->> 'name')
    INTO v_new, v_names FROM jsonb_array_elements(v_live) e
   -- Another creation time is another server, but an adopted row, unowned and protected, has the slightly later one of its object.
   WHERE NOT EXISTS (SELECT 1 FROM public.servers s WHERE s.name = e.value ->> 'name' AND s.deleted_at IS NULL
           AND (v_rebuild OR s.created_at = (e.value ->> 'created_at')::timestamptz
             OR (e.value ->> 'owner_id' IS NULL AND (e.value ->> 'protected')::boolean
               AND (e.value ->> 'created_at')::timestamptz - s.created_at BETWEEN interval '-1 second' AND interval '1 minute')));

  -- The volumes stay as they are, so the columns that say which backup a world came from do too, unless an adopted row lost them.
  SELECT string_agg(format('%1$I = l.%1$I', a.attname), ', ') INTO v_sets FROM pg_catalog.pg_attribute a
   WHERE a.attrelid = 'public.servers'::regclass AND NOT a.attisdropped
     AND a.attname IN ('restored_backup_id', 'restored_at', 'world_seq') AND (v_live -> 0) ? a.attname::text;
  IF NOT v_rebuild AND v_sets IS NOT NULL THEN
    EXECUTE 'UPDATE public.servers s SET ' || v_sets
      || ' FROM jsonb_populate_recordset(NULL::public.servers, $1) l WHERE l.name = s.name AND s.deleted_at IS NULL'
      || ' AND (l.created_at = s.created_at OR l.restored_at IS NOT NULL)' USING v_live;
  END IF;

  IF v_new IS NULL THEN
    RETURN;
  END IF;
  DELETE FROM public.server_aliases WHERE server_name = ANY (v_names);
  DELETE FROM public.server_allowlist WHERE server_name = ANY (v_names);
  DELETE FROM public.server_collaborators WHERE server_name = ANY (v_names);
  DELETE FROM public.server_schedules WHERE server_name = ANY (v_names);
  SELECT string_agg(format('%I', a.attname), ', '), string_agg(format('%1$I = EXCLUDED.%1$I', a.attname), ', ')
    INTO v_cols, v_sets FROM pg_catalog.pg_attribute a
   WHERE a.attrelid = 'public.servers'::regclass AND a.attnum > 0 AND NOT a.attisdropped AND (v_new -> 0) ? a.attname::text;
  EXECUTE format('INSERT INTO public.servers (%1$s) SELECT %1$s FROM jsonb_populate_recordset(NULL::public.servers, $1) '
    || 'ON CONFLICT (name) DO UPDATE SET %2$s', v_cols, v_sets) USING v_new;
  INSERT INTO public.server_aliases (subdomain, server_name)
    SELECT a.value ->> 'subdomain', a.value ->> 'server_name' FROM jsonb_array_elements(v_aliases) a
     WHERE a.value ->> 'server_name' = ANY (v_names)
    ON CONFLICT DO NOTHING;
  PERFORM set_config('felis.new_servers', to_jsonb(v_names)::text, true);
  RAISE WARNING '% server(s) created since the backup stay on the platform: %', cardinality(v_names), array_to_string(v_names, ', ');
EXCEPTION WHEN OTHERS THEN
  RAISE WARNING 'the servers created since the backup could not be kept in the list: %', SQLERRM;
END
$felis$;

DO $felis$
DECLARE
  v_names text[] := ARRAY(SELECT jsonb_array_elements_text(coalesce(nullif(current_setting('felis.new_servers', true), ''), '[]')::jsonb));
  v_accounts text[] := ARRAY(SELECT u.id FROM public.users u WHERE u.deleted_at IS NULL);
  v_table text;
  v_rows jsonb;
  v_cols text;
BEGIN
  FOREACH v_table IN ARRAY ARRAY['server_allowlist', 'server_collaborators', 'server_schedules'] LOOP
    -- Schedules get a new id, and references to accounts that the backup lacks are cleared.
    SELECT jsonb_agg((e.value - 'id') || (
             SELECT coalesce(jsonb_object_agg(k.col, NULL::text), '{}') FROM unnest(ARRAY['owner_id', 'author_id', 'granted_by']) k (col)
              WHERE NOT (e.value ->> k.col = ANY (v_accounts))))
      INTO v_rows FROM jsonb_array_elements(coalesce(nullif(current_setting('felis.' || v_table, true), ''), '[]')::jsonb) e
     WHERE e.value ->> 'server_name' = ANY (v_names) AND (NOT (e.value ? 'user_id') OR e.value ->> 'user_id' = ANY (v_accounts));
    CONTINUE WHEN v_rows IS NULL;
    SELECT string_agg(format('%I', a.attname), ', ') INTO v_cols FROM pg_catalog.pg_attribute a
     WHERE a.attrelid = ('public.' || v_table)::regclass AND a.attnum > 0 AND NOT a.attisdropped AND (v_rows -> 0) ? a.attname::text;
    EXECUTE format('INSERT INTO public.%1$I (%2$s) SELECT %2$s FROM jsonb_populate_recordset(NULL::public.%1$I, $1)', v_table, v_cols) USING v_rows;
  END LOOP;
EXCEPTION WHEN OTHERS THEN
  RAISE WARNING 'the schedules, collaborators and allowed players of the servers created since the backup could not be kept: %', SQLERRM;
END
$felis$;

-- A new world backup has to count as newer than every world_seq, also one that names a deleted backup.
DO $felis$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid = 'public.world_backups'::regclass AND attname = 'seq') THEN
    PERFORM setval(q.seq, greatest(nextval(q.seq), (SELECT max(b.seq) FROM public.world_backups b), (SELECT max(s.world_seq) FROM public.servers s)))
      FROM (SELECT pg_get_serial_sequence('public.world_backups', 'seq')::regclass AS seq) q;
  END IF;
END
$felis$;

-- A rebuild restores only the backups up to this seq; the upgrade numbers the backups of an older version from 1.
DO $felis$
DECLARE
  v_newest text := 'count(*)';
BEGIN
  IF current_setting('felis.reconcile') <> 'rebuild' THEN
    RETURN;
  END IF;
  IF EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid = 'public.world_backups'::regclass AND attname = 'seq') THEN
    v_newest := 'coalesce(max(seq), 0)';
  END IF;
  EXECUTE 'UPDATE public.platform_settings SET value = to_jsonb((SELECT ' || v_newest
    || ' FROM public.world_backups)) WHERE key = ''host_rebuilt''';
END
$felis$;
