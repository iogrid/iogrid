-- What a key is good for, and who has made it. A key from before has neither: it is good for everything, and
-- nobody knows whose it is.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE api_key ADD COLUMN IF NOT EXISTS scope TEXT NOT NULL DEFAULT '';
ALTER TABLE api_key ADD COLUMN IF NOT EXISTS user_id UUID;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- A key with a scope would be good for everything afterwards, so these end.
UPDATE api_key SET revoked_at = now() WHERE scope <> '' AND revoked_at IS NULL;
ALTER TABLE api_key DROP COLUMN IF EXISTS scope;
ALTER TABLE api_key DROP COLUMN IF EXISTS user_id;
-- +goose StatementEnd
