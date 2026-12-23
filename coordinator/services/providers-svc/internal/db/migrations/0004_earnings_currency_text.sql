-- Let earnings_entries hold the $GRID currency code.
--
-- Background
--   0001 declared currency as CHAR(3), for ISO codes such as USD. The native
--   ledger currency is $GRID (#312), so CreditEarnings writes 'GRID', and
--   Postgres refused every such row: "value too long for type character(3)".
--   No provider earnings could be stored at all.

-- +goose Up
-- +goose StatementBegin

ALTER TABLE earnings_entries
    ALTER COLUMN currency DROP DEFAULT,
    ALTER COLUMN currency TYPE TEXT,
    ALTER COLUMN currency SET DEFAULT 'GRID';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

-- Fails while GRID rows exist: cutting them to three letters would lose data.
ALTER TABLE earnings_entries
    ALTER COLUMN currency DROP DEFAULT,
    ALTER COLUMN currency TYPE CHAR(3),
    ALTER COLUMN currency SET DEFAULT 'USD';

-- +goose StatementEnd
