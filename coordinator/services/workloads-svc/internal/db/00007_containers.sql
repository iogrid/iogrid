-- +goose Up
-- Containers (docs/adr/0014) wait in the queue of the builds.
--   container_spec  what build-gateway demands of the machine for one
--
-- Additive: the previous release names its columns and reads only builds of the types that it
-- knows, so old and new pods can run side by side. The index of 00004 stays for it.
ALTER TABLE workloads
    ADD COLUMN IF NOT EXISTS container_spec JSONB;

CREATE INDEX IF NOT EXISTS idx_workloads_live_orders
    ON workloads (submitted_at)
    WHERE type IN ('ios_build', 'android_build', 'container') AND status IN ('queued', 'dispatched', 'running');

-- +goose Down
DROP INDEX IF EXISTS idx_workloads_live_orders;
ALTER TABLE workloads
    DROP COLUMN IF EXISTS container_spec;
