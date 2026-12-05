-- Live keys created without an expiry get the one-year maximum from today.
UPDATE api_tokens SET expires_at = now() + interval '365 days'
WHERE expires_at IS NULL AND revoked_at IS NULL;
