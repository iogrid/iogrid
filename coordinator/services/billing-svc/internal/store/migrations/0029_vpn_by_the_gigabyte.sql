-- The VPN of somebody who is signed in, paid by the gigabyte from the balance (docs/contracts/account-app-v1.md).
-- not-only-adding: the check of credit_entry.kind gets one word more, so all that the version before writes still passes. Both
-- tables are taken first, for at most 200 ms at a try, and have some thousand rows.

-- +goose Up
-- +goose StatementBegin
-- As in 0019 and 0022 to 0027: billing-svc of the version before is at work while this runs.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE credit_account, credit_entry IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0029 did not get the tables of the ledger for itself: start again';
END $$;

INSERT INTO price (item, currency, amount) VALUES ('vpn_gb', 'GRID', 1000000000)
    ON CONFLICT (item) DO NOTHING;

ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'topup', 'takeback', 'reserve', 'close', 'refund', 'freeze', 'unfreeze', 'send', 'send_back', 'storage', 'earned', 'vpn', 'vpn_gb'));

-- What the VPN has used and nobody has paid yet, because it is less than the smallest part that is charged: bytes, a
-- hundred times, so that it is a whole number. It is the account's, else many short connections would cost nothing.
ALTER TABLE credit_account ADD COLUMN IF NOT EXISTS vpn_rest BIGINT NOT NULL DEFAULT 0 CHECK (vpn_rest >= 0);

-- How much of a connection is counted already, so that the same count again costs nothing. A row goes a month after the
-- last count, when nobody knows any more whose the connection was.
CREATE TABLE IF NOT EXISTS vpn_use (
    connection   UUID PRIMARY KEY,
    workspace_id UUID   NOT NULL,
    bytes        BIGINT NOT NULL CHECK (bytes >= 0),
    day          DATE   NOT NULL -- of the last count
);

-- An entry for each minute would say for ever when somebody was on the VPN. So there is one for a workspace and a day,
-- with the day as its time, and until that day is over it grows. Every other entry stays as it was written.
CREATE OR REPLACE FUNCTION credit_entry_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_at := CASE WHEN NEW.kind = 'vpn_gb' THEN date_trunc('day', now(), 'UTC') ELSE clock_timestamp() END;
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF OLD.kind = 'vpn_gb' AND OLD.created_at = date_trunc('day', now(), 'UTC') AND NEW.available < OLD.available
           AND to_jsonb(NEW) - 'available' = to_jsonb(OLD) - 'available' THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'an entry of the ledger is never changed or removed';
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- What was paid stays in the books, so the word vpn_gb stays allowed there.
CREATE OR REPLACE FUNCTION credit_entry_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_at := clock_timestamp();
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'an entry of the ledger is never changed or removed';
END $$;
DROP TABLE IF EXISTS vpn_use;
ALTER TABLE credit_account DROP COLUMN IF EXISTS vpn_rest;
DELETE FROM price WHERE item = 'vpn_gb';
-- +goose StatementEnd
