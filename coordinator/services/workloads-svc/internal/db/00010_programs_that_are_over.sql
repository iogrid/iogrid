-- +goose Up
-- From this release on the queue forgets at the end of a program what its customer has said of it: the image, the path
-- that says whether it is ready, and that it has settings (store.go, forget). This does the same once for those that
-- were over before. Their sizes and times stay.
--
-- Additive: no release needs these of a program that is over, so old and new pods can run side by side.
UPDATE workloads
   SET program_spec = program_spec || '{"Image": "", "Ready": "", "EnvNames": null}'
 WHERE type = 'program' AND status IN ('succeeded', 'failed', 'timed_out', 'cancelled', 'rejected');

UPDATE workload_assignments a
   SET image = ''
  FROM workloads w
 WHERE w.id = a.workload_id AND a.image <> ''
   AND w.type = 'program' AND w.status IN ('succeeded', 'failed', 'timed_out', 'cancelled', 'rejected');

-- +goose Down
-- What is forgotten does not come back.
SELECT 1;
