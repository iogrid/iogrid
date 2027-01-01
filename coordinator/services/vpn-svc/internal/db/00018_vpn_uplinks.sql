-- +goose Up
-- +goose StatementBegin
-- What the internet connection of a computer counts as, as providers-svc measures it: 'home' or 'datacenter', with an
-- address that is 'fixed' or 'changing'.
ALTER TABLE vpn_providers
    ADD COLUMN uplink_kind    TEXT NOT NULL DEFAULT 'unknown',
    ADD COLUMN uplink_address TEXT NOT NULL DEFAULT 'unknown';
-- The kind that somebody asked for, '' for any. Another computer for the same connection has to be one of it.
ALTER TABLE vpn_sessions ADD COLUMN asked_kind TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE vpn_sessions DROP COLUMN IF EXISTS asked_kind;
ALTER TABLE vpn_providers DROP COLUMN IF EXISTS uplink_address, DROP COLUMN IF EXISTS uplink_kind;
-- +goose StatementEnd
