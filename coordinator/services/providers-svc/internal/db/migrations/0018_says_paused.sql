-- +goose Up
-- +goose StatementBegin
-- What a program has said with its last heartbeat: that its owner has paused the computer there. vpn-svc gives such
-- a computer no new connection. A column, so that a restart of providers-svc does not forget it.
--
-- IF NOT EXISTS and lock_timeout: see 0016.
SET LOCAL lock_timeout = '5s';
ALTER TABLE providers ADD COLUMN IF NOT EXISTS says_paused BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS says_paused;
-- +goose StatementEnd
