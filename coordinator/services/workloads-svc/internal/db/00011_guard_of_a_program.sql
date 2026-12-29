-- +goose Up
-- How far the ioGrid program on a computer protects its owner and a customer's program from each other, as it says
-- itself (docs/contracts/programs-v1.md, 3). 0: from before it said so. Such a computer gets no customer's program.
--
-- Additive: the previous release names its columns, so old and new pods can run side by side.
ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS program_guard INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS program_guard;
