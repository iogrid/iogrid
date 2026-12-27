-- +goose Up
-- +goose StatementBegin

-- The mails that are not a way to sign in (docs/adr/0017-mails-that-people-need.md). A row is
-- written once for an event, and says what became of its mail. It is the memory that a second word
-- about the same event meets, so it stays for a while after the mail, without the address and
-- without what stood in the mail.
CREATE TABLE mails (
    id        UUID PRIMARY KEY DEFAULT gen_random_uuid(), -- also the Message-ID
    kind      TEXT NOT NULL,                              -- package mails
    event     TEXT NOT NULL,                              -- the name of the event, the same from everybody who tells of it
    about     TEXT NOT NULL,                              -- whose event it is: a computer, a workspace
    user_id   UUID REFERENCES users (id) ON DELETE CASCADE, -- whose proven address it goes to, asked for when it is sent
    address   TEXT NOT NULL DEFAULT '',                   -- of somebody without an account
    facts     JSONB NOT NULL DEFAULT '{}',
    made_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ends_at   TIMESTAMPTZ NOT NULL,                       -- after that it is no news any more
    tries     INT NOT NULL DEFAULT 0,                     -- the number of the newest try. An older one may do nothing
    next_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    handed_at TIMESTAMPTZ,                                -- the mail server was given the end of the mail
    over_at   TIMESTAMPTZ,
    state     TEXT NOT NULL DEFAULT 'waiting'
              CHECK (state IN ('waiting', 'sent', 'unsure', 'refused', 'late', 'stopped')),
    UNIQUE (kind, event),
    CHECK ((state = 'waiting') = (over_at IS NULL))
);
CREATE INDEX mails_waiting ON mails (next_at) WHERE state = 'waiting';
CREATE INDEX mails_about ON mails (kind, about, made_at);
CREATE INDEX mails_user ON mails (user_id);
CREATE INDEX mails_made ON mails (made_at);

-- When somebody was told that the thing has opened: once.
ALTER TABLE wishes ADD COLUMN told_at TIMESTAMPTZ;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

ALTER TABLE wishes DROP COLUMN IF EXISTS told_at;
DROP TABLE IF EXISTS mails;

-- +goose StatementEnd
