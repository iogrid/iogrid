-- +goose Up
-- The owner of a Mac switches off from any device what it does for others (ADR 0011). The answer
-- to its next poll says so. It is the only order that a Mac takes from us.
--   off_order      counts his orders, so that the Mac does each once
--   off_platforms  what those want switched off that it has not done yet
--   off_done       the last one that it has done, from its poll; -1: its program is older and
--                  knows no such order
--   renews         its owner has changed something: it takes nothing more, and starts again
--                  when nothing runs there. A phone goes on elsewhere
--
-- Additive: the previous release names its columns, so old and new pods can run side by side.
ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS off_order     BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS off_platforms TEXT[]  NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS off_done      BIGINT  NOT NULL DEFAULT -1,
    ADD COLUMN IF NOT EXISTS renews        BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS off_order,
    DROP COLUMN IF EXISTS off_platforms,
    DROP COLUMN IF EXISTS off_done,
    DROP COLUMN IF EXISTS renews;
