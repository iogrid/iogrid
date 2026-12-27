-- +goose Up
-- One computer may ask twice: for builds and phones, and for customers' programs (docs/contracts/programs-v1.md).
-- Each question says only its own half of the row in build_macs, so none of them wipes out the other half.
--   program_poll_at  when it asked for programs last; last_poll_at stays that of the other question
--   program_ai       the models of docs/adr/0019 that it could begin with now
--
-- Additive: the previous release names its columns, so old and new pods can run side by side. A computer that has
-- only asked an old pod is still found by last_poll_at and platforms.
ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS program_poll_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS program_ai      TEXT[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS program_poll_at,
    DROP COLUMN IF EXISTS program_ai;
