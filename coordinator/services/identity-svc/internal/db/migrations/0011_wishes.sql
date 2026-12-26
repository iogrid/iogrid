-- +goose Up
-- +goose StatementBegin

-- What people leave at the website with their address (docs/adr/0010-invited-only.md): they ask
-- for an invitation, or want one mail on the day something opens. Anybody can type any address,
-- so a row proves nothing, and nothing is mailed because of one. The address is written as in
-- invited_addresses.
CREATE TABLE wishes (
    address  TEXT NOT NULL,
    what     TEXT NOT NULL,                       -- 'invitation', or what is not open: vpn, small, box, gpu, home
    wants    TEXT NOT NULL DEFAULT '',            -- with an invitation: phone, mac, both, vpn
    asked_at TIMESTAMPTZ NOT NULL DEFAULT now(),  -- the first time
    PRIMARY KEY (address, what)
);
CREATE INDEX wishes_asked_at ON wishes (asked_at);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP TABLE IF EXISTS wishes;

-- +goose StatementEnd
