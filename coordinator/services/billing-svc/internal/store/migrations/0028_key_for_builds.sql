-- What the builds of a key may cost in 24 hours, in nano-GRID. NULL: no limit of its own.

-- +goose Up
-- +goose StatementBegin
-- As in 0026: every key is checked in this table meanwhile, and whoever comes after a lock that waits waits too. So it is
-- taken at once, or given back after a moment and tried again.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE api_key IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0028 did not get the table of the keys for itself: start again';
END $$;

ALTER TABLE api_key ADD COLUMN IF NOT EXISTS daily_limit BIGINT CHECK (daily_limit > 0);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- A key with a limit would order without one afterwards, so these end.
UPDATE api_key SET revoked_at = now() WHERE daily_limit IS NOT NULL AND revoked_at IS NULL;
ALTER TABLE api_key DROP COLUMN IF EXISTS daily_limit;
-- +goose StatementEnd
