-- +goose Up
-- +goose StatementBegin

-- One row for each time somebody asks for a sign-in code at the website
-- (docs/adr/0010-invited-only.md), whether or not a mail leaves. The rows are the
-- limits of the hour too, and are deleted after it.
CREATE TABLE sign_in_codes (
    id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    address   TEXT NOT NULL,
    mailbox   TEXT NOT NULL,                 -- the same for every spelling of the address
    browser   TEXT NOT NULL,                 -- the hash of the secret in its cookie
    code_hash TEXT NOT NULL DEFAULT '',      -- keyed with that secret; empty: no code was made
    tries     INTEGER NOT NULL DEFAULT 0,    -- the wrong ones
    used      BOOLEAN NOT NULL DEFAULT FALSE,
    asked_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX sign_in_codes_asked_at ON sign_in_codes (asked_at);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP TABLE IF EXISTS sign_in_codes;

-- +goose StatementEnd
