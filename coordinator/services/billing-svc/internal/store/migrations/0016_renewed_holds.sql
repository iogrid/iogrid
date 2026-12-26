-- +goose Up
-- +goose StatementBegin

-- A phone in the browser runs without a time limit (docs/adr/0004-paying-for-builds.md).
-- Its hold covers a slice of its time and grows with each further slice, while it runs.
-- The growth is no entry of its own: between the entries 'reserve' and 'close' of such a
-- hold the account is its entries, moved by price * (reserved_minutes - first_minutes).
ALTER TABLE credit_hold
    ADD COLUMN IF NOT EXISTS first_minutes INTEGER, -- what 'reserve' has booked; empty: the hold never grows
    ADD COLUMN IF NOT EXISTS slice         INTEGER NOT NULL DEFAULT 0, -- the last one that was taken
    ADD COLUMN IF NOT EXISTS renewed_at    TIMESTAMPTZ;
ALTER TABLE credit_hold DROP CONSTRAINT IF EXISTS credit_hold_growth;
ALTER TABLE credit_hold ADD CONSTRAINT credit_hold_growth CHECK (
    CASE WHEN first_minutes IS NULL THEN slice = 0
         ELSE first_minutes BETWEEN 1 AND reserved_minutes AND slice >= 0 END);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE credit_hold DROP CONSTRAINT IF EXISTS credit_hold_growth;
ALTER TABLE credit_hold
    DROP COLUMN IF EXISTS renewed_at,
    DROP COLUMN IF EXISTS slice,
    DROP COLUMN IF EXISTS first_minutes;
-- +goose StatementEnd
