-- +goose Up
-- +goose StatementBegin
-- One row per signed $GRID payout. The settlement-worker writes it BEFORE it
-- sends the transaction, so after any crash the next tick knows which signature
-- to ask the chain about instead of paying again.
--
--   open     the outcome is not known yet
--   settled  the transfer is final on chain, its ledger rows are settled
--   failed   it is final on chain with an error, nothing was moved
--   expired  it is in no block and can no longer get into one
CREATE TABLE IF NOT EXISTS grid_payout_attempt (
    id                      UUID PRIMARY KEY,
    signature               VARCHAR(128) NOT NULL UNIQUE,
    signed_tx               BYTEA NOT NULL,               -- the exact bytes to send again
    recipient_wallet        VARCHAR(64) NOT NULL,
    amount_atomic           BIGINT NOT NULL CHECK (amount_atomic > 0),
    last_valid_block_height BIGINT NOT NULL,              -- no later block can contain it
    genesis_hash            VARCHAR(64) NOT NULL,         -- the chain it was signed for
    anchor_slot             BIGINT NOT NULL,              -- a final block older than the signature
    anchor_block_height     BIGINT NOT NULL,
    status                  VARCHAR(16) NOT NULL DEFAULT 'open'
                            CHECK (status IN ('open', 'settled', 'failed', 'expired')),
    note                    TEXT,                         -- why it failed or was closed by hand
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    closed_at               TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS grid_payout_attempt_open_idx
    ON grid_payout_attempt(created_at) WHERE status = 'open';

-- The ledger rows each payout covers. An open or settled payout holds its rows:
-- the unique index lets no second payout have them, whatever the code does.
CREATE TABLE IF NOT EXISTS grid_payout_attempt_row (
    attempt_id    UUID NOT NULL REFERENCES grid_payout_attempt(id),
    ledger        VARCHAR(16) NOT NULL CHECK (ledger IN ('session', 'build')),
    row_id        UUID NOT NULL,          -- grid_settlement.id or grid_build_settlement.id
    amount_atomic BIGINT NOT NULL,
    holds_row     BOOLEAN NOT NULL DEFAULT TRUE,   -- FALSE once the payout failed or expired
    PRIMARY KEY (attempt_id, ledger, row_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS grid_payout_attempt_row_held_idx
    ON grid_payout_attempt_row(ledger, row_id) WHERE holds_row;

-- Rows from before the first start of a worker that records its payouts. The
-- old worker may have paid them without recording it, so they wait until
-- somebody has compared them with the chain and set checked_at. The worker
-- writes the single row at its first tick. See
-- docs/runbooks/2026-05-24-solana-local-validator.md.
CREATE TABLE IF NOT EXISTS grid_payout_legacy_check (
    singleton  BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    cutoff     TIMESTAMPTZ NOT NULL,
    checked_at TIMESTAMPTZ
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS grid_payout_legacy_check;
DROP TABLE IF EXISTS grid_payout_attempt_row;
DROP TABLE IF EXISTS grid_payout_attempt;
-- +goose StatementEnd
