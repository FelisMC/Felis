-- Record when each upload arrived and which reviewers actually downloaded each context digest.
ALTER TABLE image_submissions ADD COLUMN context_uploaded_at timestamptz;

CREATE TABLE submission_context_downloads (
  submission_id  text NOT NULL REFERENCES image_submissions(id) ON DELETE CASCADE,
  reviewer_id    text NOT NULL,
  context_sha256 text NOT NULL,
  downloaded_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (submission_id, reviewer_id, context_sha256)
);
