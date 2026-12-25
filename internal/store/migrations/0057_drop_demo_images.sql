-- Removes the seeded entries of two demo images that no installation ships.
DELETE FROM image_whitelist
WHERE image_ref IN ('registry.felis.svc:5000/felis/lobby:demo', 'registry.felis.svc:5000/felis/paper:demo')
  AND source = 'recommended'
  AND added_by = 'felis-platform'
  AND build_id IS NULL;
