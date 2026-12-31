-- +goose Up
-- +goose StatementBegin
-- Which address a computer had when: a report of misuse names an exit's address and a time, and a home gets a new address
-- again and again. Kept for a month after a computer has another one, see store.addressKept.
--
-- lock_timeout: the reference to providers waits for whoever writes there, and whoever waits stops every sign of life of
-- every machine behind him. So the new version ends and starts again.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS provider_addresses (
    provider_id UUID NOT NULL REFERENCES providers (id) ON DELETE CASCADE,
    address     INET NOT NULL,
    since       TIMESTAMPTZ, -- none: it had it already when we began to write this down
    until       TIMESTAMPTZ  -- none: its last one
);
CREATE UNIQUE INDEX IF NOT EXISTS provider_addresses_last ON provider_addresses (provider_id) WHERE until IS NULL;
CREATE INDEX IF NOT EXISTS provider_addresses_address ON provider_addresses (address);
CREATE INDEX IF NOT EXISTS provider_addresses_until ON provider_addresses (until) WHERE until IS NOT NULL;

INSERT INTO provider_addresses (provider_id, address)
SELECT id, public_ip FROM providers WHERE public_ip IS NOT NULL
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS provider_addresses;
-- +goose StatementEnd
