-- Bind approval to the reviewed context digest; legacy NULL digests require reupload.
ALTER TABLE image_submissions ADD COLUMN context_sha256 text;

-- The build refuses any other bytes, so a context swapped after approval fails it.
ALTER TABLE image_builds ADD COLUMN context_digest text;
