-- +goose Up
-- +goose StatementBegin
-- #843: builds were orphaned when workloads-svc restarted. The columns below
-- let any replica decide, from the database alone, what may happen to an iOS
-- build after a restart:
--   delivered_at IS NULL  no daemon ever received the attempt → it can safely be
--                         handed to another provider (no double run)
--   last_seen_at          last poll or status report of the provider while the
--                         attempt was live → tells a busy provider from a gone one
--
-- Additive: both columns are nullable and the previous release names its columns
-- explicitly, so old and new pods can run side by side during the rollout. The
-- ALTER comes first because its lock makes a second pod that starts at the same
-- moment wait until this migration is through.
ALTER TABLE workload_assignments
    ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_seen_at TIMESTAMPTZ;

-- Attempts that were live before this release may already be running on a Mac:
-- count them as delivered, so they are never given to a second provider.
UPDATE workload_assignments
   SET delivered_at = created_at, last_seen_at = NOW()
 WHERE latest_status IN ('dispatched', 'running')
   AND delivered_at IS NULL
   AND workload_id IN (SELECT id FROM workloads WHERE type = 'ios_build');

-- Queued builds are placed from now on. One that was left behind long ago must
-- not start on a Mac today.
UPDATE workloads
   SET status = 'rejected', finished_at = NOW()
 WHERE type = 'ios_build' AND status = 'queued' AND submitted_at < NOW() - INTERVAL '30 minutes';

-- The builds the dispatcher's sweep reads every few seconds.
CREATE INDEX IF NOT EXISTS idx_workloads_live_ios_builds
    ON workloads (submitted_at)
    WHERE type = 'ios_build' AND status IN ('queued', 'dispatched', 'running');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_workloads_live_ios_builds;
ALTER TABLE workload_assignments
    DROP COLUMN IF EXISTS last_seen_at,
    DROP COLUMN IF EXISTS delivered_at;
-- +goose StatementEnd
