-- +goose Up
-- +goose StatementBegin
-- A guest goes out through a home that is somebody else's (ADR 0033). The connection itself is a row of vpn_sessions, as
-- with every other exit: it says which number used which computer, and is forgotten after 31 days. Here stands only what
-- lets the guest in, and only as long as the connection lasts: its key for the tunnel and the fingerprint of its secret.
CREATE TABLE vpn_way_guests (
    session_id  UUID PRIMARY KEY REFERENCES vpn_sessions (id) ON DELETE CASCADE,
    public_key  BYTEA NOT NULL CHECK (octet_length(public_key) = 32),
    secret_hash BYTEA NOT NULL
);

-- That the connection went through a home. It stays when the row above is gone: such a connection is never brought to
-- another computer, and whoever asks for it is not told which computer it is.
ALTER TABLE vpn_sessions ADD COLUMN through_home BOOLEAN NOT NULL DEFAULT false;

-- The owner has switched sharing off on the website, and the computer has not said yet that it has written it down. Until
-- then nobody is brought to it.
CREATE TABLE vpn_way_offs (
    computer_id UUID PRIMARY KEY,
    at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- How long a computer was there for others on a day. Whoever shares has the month of the VPN for nothing, and a week is
-- what decides that; older days are deleted.
CREATE TABLE vpn_way_shared (
    account_id  TEXT NOT NULL,
    computer_id UUID NOT NULL,
    day         DATE NOT NULL,
    seconds     INTEGER NOT NULL CHECK (seconds BETWEEN 0 AND 86400),
    PRIMARY KEY (account_id, computer_id, day)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE vpn_way_shared;
DROP TABLE vpn_way_offs;
ALTER TABLE vpn_sessions DROP COLUMN through_home;
DROP TABLE vpn_way_guests;
-- +goose StatementEnd
