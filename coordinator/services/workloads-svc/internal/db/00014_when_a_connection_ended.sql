-- +goose Up
-- When the pod that carries a connection of the proxy said last that it is open. It says so each minute, so a connection
-- whose end nobody could write down, because its pod or this database was gone, ended about then.
-- NULL: the order is no such connection, or is from before anybody said it.
--
-- Additive: the previous release names its columns, so old and new pods can run side by side.
ALTER TABLE workloads
    ADD COLUMN IF NOT EXISTS seen_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE workloads
    DROP COLUMN IF EXISTS seen_at;
