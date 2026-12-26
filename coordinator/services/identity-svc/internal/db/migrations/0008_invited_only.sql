-- +goose Up
-- +goose StatementBegin

-- Who signs in while the installation is closed (docs/adr/0010-invited-only.md).
-- `identity-svc invited` writes it, in small letters and with the letters of the
-- domain, as every other address of a sign-in is written down.
CREATE TABLE invited_addresses (
    address  TEXT PRIMARY KEY,
    added_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The address that was proven when the session was opened, for the question
-- whether it is still invited. Sessions from before have none.
ALTER TABLE sessions ADD COLUMN address TEXT NOT NULL DEFAULT '';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

ALTER TABLE sessions DROP COLUMN IF EXISTS address;
DROP TABLE IF EXISTS invited_addresses;

-- +goose StatementEnd
