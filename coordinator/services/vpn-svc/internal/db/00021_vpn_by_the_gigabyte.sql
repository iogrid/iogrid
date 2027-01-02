-- not-only-adding: the index is made while nobody can write, of a column that is new and empty, over some thousand rows: a
-- few milliseconds. The version before does not know the columns and writes as ever.

-- +goose Up
-- +goose StatementBegin
-- The key of the signed-in device that has made a connection, and how much of it billing-svc has counted. Forget empties
-- both with the rest.
ALTER TABLE vpn_sessions
    ADD COLUMN key_id        UUID,
    ADD COLUMN charged_bytes BIGINT NOT NULL DEFAULT 0;
CREATE INDEX idx_vpn_sessions_of_devices ON vpn_sessions (id) WHERE key_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_vpn_sessions_of_devices;
ALTER TABLE vpn_sessions DROP COLUMN IF EXISTS charged_bytes, DROP COLUMN IF EXISTS key_id;
-- +goose StatementEnd
