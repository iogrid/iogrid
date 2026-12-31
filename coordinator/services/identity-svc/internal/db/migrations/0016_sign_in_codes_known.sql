-- +goose Up
-- +goose StatementBegin

-- Asked in a browser that has signed in with this address before: the website and the console say so.
-- These are counted apart, so nobody else can use up the codes of somebody.
ALTER TABLE sign_in_codes ADD COLUMN IF NOT EXISTS known BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

ALTER TABLE sign_in_codes DROP COLUMN IF EXISTS known;

-- +goose StatementEnd
