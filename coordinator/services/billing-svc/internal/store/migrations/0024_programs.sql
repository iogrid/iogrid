-- A customer's own programs (docs/contracts/programs-v1.md, section 7): what they cost, and what a hold is
-- for. Each run of a program is one hold, which is charged, earned, refunded and paid out as each other one.
-- Open programs do not count as open builds, and builds not as open programs.
--
-- The version before this one writes the kind 'build' and orders nothing else. It may extend or close the
-- hold of a program: its price for a minute is in the hold.

-- +goose Up
-- +goose StatementBegin

-- As in 0019 and 0022: the version before books and pays meanwhile, so the table is taken at once, or given
-- back after a moment and tried again.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE credit_account, credit_hold IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0024 did not get the tables of the ledger for itself: start again';
END $$;

INSERT INTO price (item, currency, amount) VALUES
    ('program_minute', 'GRID', 20000000),     -- a size and minute of a program that ends
    ('program_stay_minute', 'GRID', 2000000), -- a size and minute of one that stays, without a card
    ('program_card_minute', 'GRID', 30000000) -- a minute for each 16 GB of card memory that are begun
ON CONFLICT (item) DO NOTHING;

ALTER TABLE credit_hold ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'build';
ALTER TABLE credit_hold DROP CONSTRAINT IF EXISTS credit_hold_kind;
ALTER TABLE credit_hold ADD CONSTRAINT credit_hold_kind CHECK (kind IN ('build', 'program', 'ai'));

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The version before runs with this one in place. Without it, a program would look like a build.
DO $$ BEGIN
    RAISE EXCEPTION '0024 is not taken back: the version before runs with it';
END $$;
-- +goose StatementEnd
