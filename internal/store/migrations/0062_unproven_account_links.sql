-- A code from a server outside the platform never signs in to an account that already exists.
ALTER TABLE account_link_codes ADD COLUMN link_only boolean NOT NULL DEFAULT false;

-- A link older than its confirmed mark keeps it only when the audit log shows an in-game code and no profile lookup.
UPDATE account_links al SET confirmed = false
 WHERE al.verified_at < (SELECT applied_at FROM schema_migrations WHERE version = 50)
   AND NOT EXISTS (
     SELECT 1 FROM audit_logs l
      WHERE l.actor_user_id = al.user_id AND l.action = 'account.bind_redeem' AND l.actor = 'mc:' || al.mc_uuid::text)
   AND (NOT EXISTS (
       SELECT 1 FROM audit_logs l
        WHERE l.actor_user_id = al.user_id AND l.action = 'account.link')
     OR EXISTS (
       SELECT 1 FROM audit_logs l
        WHERE l.created_at BETWEEN al.verified_at AND al.verified_at + interval '10 seconds'
          AND ((l.action = 'account.link_profile' AND l.actor_user_id = al.user_id)
            OR (l.action = 'user.link_account' AND l.server_name = al.user_id))));
