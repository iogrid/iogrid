-- +goose Up
-- +goose StatementBegin

-- Each try at a code sums up the wrong ones for its mailbox within a day (store.UseCode). While
-- everybody who asks for an invitation asks for a code too, a day has many rows of others.
CREATE INDEX IF NOT EXISTS sign_in_codes_mailbox ON sign_in_codes (mailbox, asked_at);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP INDEX IF EXISTS sign_in_codes_mailbox;

-- +goose StatementEnd
