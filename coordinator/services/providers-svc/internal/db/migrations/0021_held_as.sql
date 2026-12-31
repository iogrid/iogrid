-- +goose Up
-- +goose StatementBegin
-- In which account a computer was stopped: its entry there. The reason is written for that owner, and the next owner of
-- the same computer does not read it. NULL: written by a version that did not know this, and then nobody but us reads it.
--
-- IF NOT EXISTS and lock_timeout: see 0016.
SET LOCAL lock_timeout = '5s';
ALTER TABLE held_computers ADD COLUMN IF NOT EXISTS provider_id UUID;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE held_computers DROP COLUMN IF EXISTS provider_id;
-- +goose StatementEnd
