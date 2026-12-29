-- What a key is good for, and who has made it. A key from before has neither: it is good for everything, and
-- nobody knows whose it is.

-- +goose Up
-- +goose StatementBegin
-- As in 0019 and 0022 to 0025: every key is checked in this table meanwhile, and whoever comes after a lock that waits
-- (for a dump of the database, say) waits too. So it is taken at once, or given back after a moment and tried again.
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
    RAISE EXCEPTION '0026 did not get the table of the keys for itself: start again';
END $$;

ALTER TABLE api_key ADD COLUMN IF NOT EXISTS scope TEXT NOT NULL DEFAULT '';
ALTER TABLE api_key ADD COLUMN IF NOT EXISTS user_id UUID;
CREATE INDEX IF NOT EXISTS api_key_of_person ON api_key (user_id) WHERE user_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- A key with a scope would be good for everything afterwards, so these end.
UPDATE api_key SET revoked_at = now() WHERE scope <> '' AND revoked_at IS NULL;
ALTER TABLE api_key DROP COLUMN IF EXISTS scope;
ALTER TABLE api_key DROP COLUMN IF EXISTS user_id;
-- +goose StatementEnd
