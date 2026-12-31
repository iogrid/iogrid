-- +goose Up
-- +goose StatementBegin
-- Since when a connection no longer says whose it was (store.Forget).
ALTER TABLE vpn_sessions ADD COLUMN IF NOT EXISTS forgotten_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_vpn_sessions_known ON vpn_sessions (created_at) WHERE forgotten_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_vpn_sessions_known;
ALTER TABLE vpn_sessions DROP COLUMN IF EXISTS forgotten_at;
-- +goose StatementEnd
