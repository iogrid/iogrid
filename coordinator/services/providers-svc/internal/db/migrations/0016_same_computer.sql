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
-- IF NOT EXISTS: two replicas may start at the same time.
ALTER TABLE providers ADD COLUMN IF NOT EXISTS computer_mark BYTEA;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS maybe_same_as UUID REFERENCES providers(id) ON DELETE SET NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS maybe_same_as;
ALTER TABLE providers DROP COLUMN IF EXISTS computer_mark;
-- +goose StatementEnd
