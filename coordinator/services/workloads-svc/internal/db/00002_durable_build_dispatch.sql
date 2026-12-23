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
-- explicitly, so old and new pods can run side by side during the rollout.
--
-- Unfinished builds are placed by a sweep from now on, so this also brings the
-- rows of the previous release into order. It wrote an attempt and its build in
-- separate statements and ignored errors; whatever that left behind must not
-- start on a Mac today. Builds that end here are marked "Abandoned": when they
-- ended is not known, so the build-gateway must not settle them.
DO $$
DECLARE
    finished CONSTANT TEXT[] := ARRAY['succeeded', 'failed', 'timed_out', 'cancelled', 'rejected'];
BEGIN
    -- Pods are at work meanwhile, and all of this is one transaction. Both locks
    -- are taken before anything is changed, in the order in which the previous
    -- release inserts an attempt, so that neither side can deadlock the other.
    -- A second pod that starts at the same moment waits here until the first one
    -- is through; new builds may be under way by then, so it must not go on.
    LOCK TABLE workload_assignments IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = current_schema() AND table_name = 'workload_assignments'
                  AND column_name = 'delivered_at') THEN
        RETURN;
    END IF;
    LOCK TABLE workloads IN EXCLUSIVE MODE; -- reading goes on

    ALTER TABLE workload_assignments
        ADD COLUMN delivered_at TIMESTAMPTZ,
        ADD COLUMN last_seen_at TIMESTAMPTZ;

    -- Only the newest attempt of a build counts. An older one that still looks
    -- live would be handed to its Mac as well.
    UPDATE workload_assignments a
       SET latest_status = 'rejected', rejection_reason = 'superseded by a newer attempt'
     WHERE a.latest_status <> ALL (finished)
       AND a.workload_id IN (SELECT id FROM workloads WHERE type = 'ios_build')
       AND EXISTS (SELECT 1 FROM workload_assignments n
                    WHERE n.workload_id = a.workload_id AND (n.created_at, n.id) > (a.created_at, a.id));

    -- Attempts that were live before this release may already be running on a
    -- Mac: count them as delivered, so they are never given to a second provider.
    UPDATE workload_assignments
       SET delivered_at = created_at, last_seen_at = NOW()
     WHERE latest_status <> ALL (finished)
       AND workload_id IN (SELECT id FROM workloads WHERE type = 'ios_build');

    -- The attempt ended, but that never reached the build: end it the same way.
    UPDATE workloads w
       SET status = n.latest_status, finished_at = COALESCE(w.finished_at, NOW()),
           result = jsonb_build_object('ExitCode', CASE n.latest_status WHEN 'succeeded' THEN 0 ELSE -1 END)
                 || COALESCE(w.result, '{}')
                 || jsonb_build_object('TerminalStatus', n.latest_status, 'Abandoned', true, 'Note',
                                       'closed by migration 00002: the attempt had already ended')
      FROM (SELECT DISTINCT ON (workload_id) workload_id, latest_status
              FROM workload_assignments
             ORDER BY workload_id, created_at DESC, id DESC) n
     WHERE n.workload_id = w.id AND w.type = 'ios_build'
       AND w.status <> ALL (finished) AND n.latest_status = ANY (finished);

    -- The build was dispatched, but still says queued.
    UPDATE workloads w
       SET status = a.latest_status
      FROM workload_assignments a
     WHERE a.workload_id = w.id AND a.latest_status IN ('dispatched', 'running')
       AND w.type = 'ios_build' AND w.status = 'queued';

    -- Never given to a Mac, and left behind long ago.
    UPDATE workloads w
       SET status = 'rejected', finished_at = NOW(),
           result = jsonb_build_object('TerminalStatus', 'rejected', 'ExitCode', -1, 'Abandoned', true, 'Note',
                                       'closed by migration 00002: no Mac provider ever got the build')
     WHERE type = 'ios_build' AND status <> ALL (finished) AND submitted_at < NOW() - INTERVAL '30 minutes'
       AND NOT EXISTS (SELECT 1 FROM workload_assignments a WHERE a.workload_id = w.id);

    -- The builds the dispatcher's sweep reads every few seconds.
    CREATE INDEX IF NOT EXISTS idx_workloads_live_ios_builds
        ON workloads (submitted_at)
        WHERE type = 'ios_build' AND status IN ('queued', 'dispatched', 'running');
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_workloads_live_ios_builds;
ALTER TABLE workload_assignments
    DROP COLUMN IF EXISTS last_seen_at,
    DROP COLUMN IF EXISTS delivered_at;
-- +goose StatementEnd
