-- +goose Up
-- What the queue needs to give a customer's program (docs/adr/0014) to the right computer.
--   build_macs.program_*     what the computer can give to one more program, as its last poll said
--   build_macs.processor     amd64 or arm64
--   build_macs.country       that of its address, from providers-svc
--   build_macs.address       where its last poll came from (an IPv4 address or an IPv6 /64): two copies of a
--                            program are never behind the same one. Only of computers that take programs
--   workload_assignments.stage  how far a program is: fetching, starting, ready
--   computer_hours           the hours of the last 14 days in which a computer for programs was there
--
-- Additive: the previous release names its columns, so old and new pods can run side by side.
ALTER TABLE build_macs
    ADD COLUMN IF NOT EXISTS processor               TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS program_cpus            INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS program_memory_mib      INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS program_card_memory_mib INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS program_disk_mib        INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS program_internet        BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS country                 TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS address                 TEXT    NOT NULL DEFAULT '';

ALTER TABLE workload_assignments
    ADD COLUMN IF NOT EXISTS stage TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS computer_hours (
    provider_id TEXT        NOT NULL,
    hour        TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_id, hour)
);

CREATE INDEX IF NOT EXISTS idx_workloads_runs_of_a_program
    ON workloads ((program_spec->>'ProgramID'))
    WHERE type = 'program';

-- +goose Down
DROP INDEX IF EXISTS idx_workloads_runs_of_a_program;
DROP TABLE IF EXISTS computer_hours;
ALTER TABLE workload_assignments
    DROP COLUMN IF EXISTS stage;
ALTER TABLE build_macs
    DROP COLUMN IF EXISTS processor,
    DROP COLUMN IF EXISTS program_cpus,
    DROP COLUMN IF EXISTS program_memory_mib,
    DROP COLUMN IF EXISTS program_card_memory_mib,
    DROP COLUMN IF EXISTS program_disk_mib,
    DROP COLUMN IF EXISTS program_internet,
    DROP COLUMN IF EXISTS country,
    DROP COLUMN IF EXISTS address;
