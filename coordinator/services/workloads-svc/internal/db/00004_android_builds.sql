-- +goose Up
-- Android builds and demos (docs/contracts/builds-v1) wait in the queue of the iOS builds.
--   android_build_spec  what build-gateway demands of the machine for one
--   platforms           what a provider takes, from its poll. The default is what a
--                       program means that says nothing
--   memory_mib          the most memory that it can give to one more machine
--
-- Additive: the previous release names its columns and reads only builds of the type
-- ios_build, so old and new pods can run side by side. The index of 00002 stays for it.
ALTER TABLE workloads
    ADD COLUMN IF NOT EXISTS android_build_spec JSONB;

CREATE INDEX IF NOT EXISTS idx_workloads_live_builds
    ON workloads (submitted_at)
    WHERE type IN ('ios_build', 'android_build') AND status IN ('queued', 'dispatched', 'running');

ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS platforms  TEXT[]  NOT NULL DEFAULT '{ios}',
    ADD COLUMN IF NOT EXISTS memory_mib INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS platforms,
    DROP COLUMN IF EXISTS memory_mib;
DROP INDEX IF EXISTS idx_workloads_live_builds;
ALTER TABLE workloads
    DROP COLUMN IF EXISTS android_build_spec;
