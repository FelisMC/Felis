-- Release verified email uniqueness held by accounts soft-deleted before FEL-91.
UPDATE users
   SET email_verified = false
 WHERE deleted_at IS NOT NULL AND email_verified = true;
