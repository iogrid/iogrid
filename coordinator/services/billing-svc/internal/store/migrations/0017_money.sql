-- +goose Up
-- +goose StatementBegin

-- Money that came to our wallet, and credit that is taken back
-- (docs/adr/0004-paying-for-builds.md, sections 2 and 7). Every amount is a whole number of
-- 0.000000001 GRID. Only internal/ledger writes here.

-- First the account, then the entry: each posting locks them in this order too.

-- Credit is taken back also when it is spent. Nothing else brings a balance below zero: Reserve
-- of internal/ledger gives an order no more than there is, and this check stands behind it.
ALTER TABLE credit_account ADD COLUMN IF NOT EXISTS taken_back BIGINT NOT NULL DEFAULT 0 CHECK (taken_back >= 0);
ALTER TABLE credit_account DROP CONSTRAINT IF EXISTS credit_account_available_check;
ALTER TABLE credit_account ADD CONSTRAINT credit_account_available_check CHECK (available >= -taken_back);

ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'topup', 'takeback', 'reserve', 'close', 'refund', 'freeze', 'unfreeze'));

-- What an operator found in our wallet, and what became of it.
CREATE TABLE IF NOT EXISTS credit_money (
    number       BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transaction  TEXT NOT NULL,            -- its signature on the chain. One entry is all that it brought
    sender       TEXT NOT NULL DEFAULT '', -- the wallet that it came from. Empty: nobody knows
    amount       BIGINT NOT NULL CHECK (amount > 0),
    note         TEXT NOT NULL,
    noted_by     TEXT NOT NULL,
    checked      BOOLEAN NOT NULL DEFAULT false, -- the chain has confirmed amount, token and wallet
    created_at   TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    -- operator: it waits for one. The others are final.
    state        TEXT NOT NULL DEFAULT 'operator' CHECK (state IN ('operator', 'booked', 'sent_back', 'closed')),
    workspace_id UUID REFERENCES credit_account (workspace_id), -- where it is credit
    done_at      TIMESTAMPTZ,
    done_by      TEXT NOT NULL DEFAULT '',
    done_why     TEXT NOT NULL DEFAULT '',
    CONSTRAINT credit_money_done CHECK ((state = 'operator') = (done_at IS NULL)),
    CONSTRAINT credit_money_booked CHECK ((state = 'booked') = (workspace_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS credit_money_waits ON credit_money (number) WHERE done_at IS NULL;
-- One entry for each transaction. A signature that was copied with a letter lost or wrong still
-- begins or ends like the right one, and no two real ones do.
CREATE UNIQUE INDEX IF NOT EXISTS credit_money_begins ON credit_money (left(transaction, 40));
CREATE UNIQUE INDEX IF NOT EXISTS credit_money_ends ON credit_money (right(transaction, 40));

-- Sent back and closed stand nowhere but here, so a decision is as final as an entry of the ledger.
CREATE OR REPLACE FUNCTION credit_money_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.done_at IS NULL
       AND (NEW.number, NEW.transaction, NEW.sender, NEW.amount, NEW.note, NEW.noted_by, NEW.checked, NEW.created_at)
         = (OLD.number, OLD.transaction, OLD.sender, OLD.amount, OLD.note, OLD.noted_by, OLD.checked, OLD.created_at) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'what an operator wrote down or decided is never changed or removed';
END $$;
CREATE OR REPLACE TRIGGER credit_money_row BEFORE UPDATE OR DELETE ON credit_money
    FOR EACH ROW EXECUTE FUNCTION credit_money_guard();
CREATE OR REPLACE TRIGGER credit_money_all BEFORE TRUNCATE ON credit_money
    FOR EACH STATEMENT EXECUTE FUNCTION credit_money_guard();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Fails as long as there is an entry of one of the new kinds, or a decision about money: nothing is made to forget one.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM credit_money WHERE done_at IS NOT NULL) THEN
        RAISE EXCEPTION 'operators have decided about money from our wallet, so the table stays';
    END IF;
END $$;
ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'reserve', 'close', 'refund', 'freeze', 'unfreeze'));
ALTER TABLE credit_account DROP CONSTRAINT IF EXISTS credit_account_available_check;
ALTER TABLE credit_account ADD CONSTRAINT credit_account_available_check CHECK (available >= 0);
ALTER TABLE credit_account DROP COLUMN IF EXISTS taken_back;
DROP TABLE IF EXISTS credit_money;
DROP FUNCTION IF EXISTS credit_money_guard();
-- +goose StatementEnd
