-- A month of the VPN without a limit, paid from the balance. The VPN knows a number and no name, the balance knows
-- whose it is, and no row here or there names the other one (ADR 0004, section 10, also about what is left).

-- +goose Up
-- +goose StatementBegin
-- As in 0019 and 0022 to 0026: billing-svc of the version before is at work while this runs.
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
    RAISE EXCEPTION '0027 did not get the tables of the ledger for itself: start again';
END $$;

INSERT INTO price (item, currency, amount) VALUES ('vpn_month', 'GRID', 60000000000)
    ON CONFLICT (item) DO NOTHING;

ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'topup', 'takeback', 'reserve', 'close', 'refund', 'freeze', 'unfreeze', 'send', 'send_back', 'storage', 'earned', 'vpn'));

-- A paid month. Whoever knows the fingerprint behind paid may use it once. When that was is not written down: beside the
-- times of the VPN it would say who it was.
CREATE TABLE IF NOT EXISTS vpn_month (
    paid  TEXT PRIMARY KEY CHECK (paid ~ '^[0-9a-f]{64}$'),
    claim TEXT CHECK (claim ~ '^[0-9a-f]{64}$') -- empty: nobody has used it
);
-- For the same reason the books keep only the day on which a customer of the VPN came, and not when he was last there.
UPDATE api_key SET created_at = date_trunc('day', created_at, 'UTC'), last_used_at = NULL
 WHERE label = 'consumer:self-registered' AND (last_used_at IS NOT NULL OR created_at <> date_trunc('day', created_at, 'UTC'));

CREATE OR REPLACE FUNCTION vpn_month_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.paid = OLD.paid AND (OLD.claim IS NULL OR NEW.claim = OLD.claim) THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'a paid month is used once and never removed';
END $$;
CREATE OR REPLACE TRIGGER vpn_month_row BEFORE UPDATE OR DELETE ON vpn_month
    FOR EACH ROW EXECUTE FUNCTION vpn_month_guard();
CREATE OR REPLACE TRIGGER vpn_month_all BEFORE TRUNCATE ON vpn_month
    FOR EACH STATEMENT EXECUTE FUNCTION vpn_month_guard();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- What was paid stays in the books, so the word vpn stays allowed there.
DROP TABLE IF EXISTS vpn_month;
DROP FUNCTION IF EXISTS vpn_month_guard();
DELETE FROM price WHERE item = 'vpn_month';
-- +goose StatementEnd
