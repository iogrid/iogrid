-- After how long a call for AI is given up that nobody ends. A pass straight to a computer is one call, and what was used
-- with it is known only later (docs/contracts/direct-v1.md, section 6).

-- +goose Up
-- +goose StatementBegin
-- As in 0028: every call for AI writes here, and whoever comes after a lock that waits waits too. So it is taken at once,
-- or given back after a moment and tried again.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE ai_call IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0030 did not get the table of the calls for itself: start again';
END $$;

ALTER TABLE ai_call ADD COLUMN IF NOT EXISTS lost_after INTERVAL NOT NULL DEFAULT interval '30 minutes' CHECK (lost_after > interval '0');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE ai_call DROP COLUMN IF EXISTS lost_after;
-- +goose StatementEnd
