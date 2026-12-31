-- +goose Up
-- +goose StatementBegin
-- The kinds of work that a computer may do, whatever its program reports (#863). A code can carry this limit, and
-- whoever pairs with it has it from then on. NULL: no limit. An empty list: nothing at all.
--
-- IF NOT EXISTS: two replicas may start at the same time. lock_timeout: whoever waits here for the table stops every
-- sign of life of every machine behind him. So the new version ends and starts again.
SET LOCAL lock_timeout = '5s';
ALTER TABLE pairing_tokens ADD COLUMN IF NOT EXISTS only_kinds TEXT[];
ALTER TABLE providers ADD COLUMN IF NOT EXISTS only_kinds TEXT[];
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS only_kinds;
ALTER TABLE pairing_tokens DROP COLUMN IF EXISTS only_kinds;
-- +goose StatementEnd
