-- +goose Up
-- This computer takes only programs that end by themselves, as its last poll said (docs/contracts/programs-v1.md, 2):
-- something else of its owner, builds and phones above all, waits there for the end of every program.
-- false: it takes both, or its program is from before it said so.
--
-- Additive: the previous release names its columns, so old and new pods can run side by side.
ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS program_only_ends BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS program_only_ends;
