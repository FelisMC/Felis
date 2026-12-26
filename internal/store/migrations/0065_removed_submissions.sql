-- The hourly cleanup deletes the stored context of each listed submission, because the row that named it is gone.
CREATE TABLE removed_submissions (
  submission_id text PRIMARY KEY,
  removed_at    timestamptz NOT NULL DEFAULT now()
);
