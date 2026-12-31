-- +goose Up
-- +goose StatementBegin
-- Which model a computer is, so that it is drawn as its own box whatever its name is (#1172): "Mac16,10" as Apple
-- calls it, or "laptop", "desktop", "server". NULL: an older program, or a computer that does not know it.
--
-- IF NOT EXISTS: two replicas may start at the same time. lock_timeout: a dump of the database holds this table for as
-- long as it takes, and whoever waits for it here stops every sign of life that comes after him. So the new version ends
-- and starts again, and the one from before goes on working meanwhile.
SET LOCAL lock_timeout = '5s';
ALTER TABLE providers ADD COLUMN IF NOT EXISTS model TEXT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS model;
-- +goose StatementEnd
