-- +goose Up
-- +goose StatementBegin
-- The owner's own devices for the VPN through his own computer (docs/contracts/vpn-way-v1.md, ADR 0017).
-- A device is one row until its owner removes it. The secret that it shows is kept as its hash only.
CREATE TABLE vpn_devices (
    id           UUID PRIMARY KEY,
    account_id   TEXT        NOT NULL,
    name         TEXT        NOT NULL,
    public_key   BYTEA       NOT NULL CHECK (octet_length(public_key) = 32),
    secret_hash  BYTEA       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ
);
CREATE INDEX idx_vpn_devices_account ON vpn_devices (account_id, created_at);

-- A code lets one device in, once, for a few minutes. The code itself is kept nowhere.
CREATE TABLE vpn_device_codes (
    code_hash  BYTEA PRIMARY KEY,
    account_id TEXT        NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_vpn_device_codes_expires ON vpn_device_codes (expires_at);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_device_codes;
DROP TABLE IF EXISTS vpn_devices;
-- +goose StatementEnd
