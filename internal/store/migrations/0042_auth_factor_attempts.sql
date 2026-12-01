CREATE TABLE IF NOT EXISTS auth_factor_attempts (
    bucket_key   TEXT PRIMARY KEY,
    window_start TIMESTAMPTZ NOT NULL,
    attempts     INTEGER NOT NULL DEFAULT 0
);
