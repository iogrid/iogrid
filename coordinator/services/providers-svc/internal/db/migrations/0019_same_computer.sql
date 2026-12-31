-- +goose Up
-- +goose StatementBegin
-- One computer stands once on its owner's page, also when it is set up again (#1075).
--
-- computer_mark says that two entries of ONE owner are the same hardware. It is a hash over the owner's id and the
-- mark that the program sends, which is a hash itself: the same computer at two owners has two values here, and
-- neither is a number that the computer has anywhere else. There is no index on it on purpose: nothing may look for
-- a mark across owners. NULL: an older program, a virtual machine, or a computer without such a number.
--
-- maybe_same_as is the entry of which its owner is asked once whether this machine is it, set up again. NULL: there
-- is nothing to ask, or he has said no.
--
-- set_up_at is when the machine got the key that it has, by being set up again. What it had to do before that is
-- nobody's any more, see build-trust in internal/server. NULL: it still has its first key.
--
-- two_computers says that another computer has this computer_mark as well: its owner has said so, or the key from
-- before was heard next to the new one. From then on he is asked each time, and nothing is taken over without him.
--
-- old_key_seen_at is when that key was heard last, next to the new one. NULL: never.
--
-- programs_before has one row for each program that had the entry before the one that has it now, from its end on:
-- its public key, since when ioGrid trusted it (NULL: it did not), and whether what it had earned was good to be paid.
--
-- IF NOT EXISTS: two replicas may start at the same time. lock_timeout: a dump of the database holds this table for as
-- long as it takes. Whoever waits for it here stops everybody who comes after him, and that is every sign of life of
-- every machine. So the new version ends and starts again, and the one from before goes on working meanwhile.
SET LOCAL lock_timeout = '5s';
ALTER TABLE providers ADD COLUMN IF NOT EXISTS computer_mark BYTEA;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS maybe_same_as UUID REFERENCES providers(id) ON DELETE SET NULL;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS set_up_at TIMESTAMPTZ;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS two_computers BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS old_key_seen_at TIMESTAMPTZ;
CREATE TABLE IF NOT EXISTS programs_before (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_id  UUID NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    ended_at     TIMESTAMPTZ NOT NULL,
    public_key   BYTEA NOT NULL,
    trusted_from TIMESTAMPTZ,
    earned       BOOLEAN NOT NULL
);
CREATE INDEX IF NOT EXISTS programs_before_provider_id ON programs_before (provider_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS programs_before;
ALTER TABLE providers DROP COLUMN IF EXISTS old_key_seen_at;
ALTER TABLE providers DROP COLUMN IF EXISTS two_computers;
ALTER TABLE providers DROP COLUMN IF EXISTS set_up_at;
ALTER TABLE providers DROP COLUMN IF EXISTS maybe_same_as;
ALTER TABLE providers DROP COLUMN IF EXISTS computer_mark;
-- +goose StatementEnd
