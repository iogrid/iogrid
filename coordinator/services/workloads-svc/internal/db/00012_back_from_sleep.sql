-- +goose Up
-- Since when a computer is back after it had not asked for a while, NULL if it never was away. A laptop that sleeps
-- wakes for some seconds now and then, and what it takes in such a moment stands still.
--
-- Additive: the previous release names its columns, so old and new pods can run side by side.
ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS back_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS back_at;
