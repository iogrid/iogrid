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
-- Who reads a computer asks for the limit of its key.
-- not-only-adding: the index holds no row while it is made, the column is new, and the table is one row for each computer
CREATE INDEX IF NOT EXISTS providers_limited_key ON providers (public_key) WHERE only_kinds IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS only_kinds;
ALTER TABLE pairing_tokens DROP COLUMN IF EXISTS only_kinds;
-- +goose StatementEnd
