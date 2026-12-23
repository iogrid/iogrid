-- +goose Up
-- +goose StatementBegin
-- Which chain + token billing-svc's balance API reads (#820). billing-svc
-- writes the single row at every boot; the settlement-worker compares it with
-- its own configuration at boot and before every tick, and pays nothing out on
-- a difference. The RPC URL is stored only as host + SHA-256 because hosted RPC
-- URLs carry an API key.
CREATE TABLE IF NOT EXISTS solana_reader (
    singleton       BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    rpc_host        TEXT NOT NULL,
    rpc_fingerprint TEXT NOT NULL,
    mint            TEXT NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS solana_reader;
-- +goose StatementEnd
