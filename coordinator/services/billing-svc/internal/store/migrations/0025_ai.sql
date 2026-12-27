-- What AI answers, transcripts and speech cost (docs/contracts/programs-v1.md, sections 6 and 7). A key
-- and one run of a model have one open hold while there are calls. It counts units instead of minutes and
-- grows and shrinks with its calls; its slices pay the owner of the computer as those of a phone do.

-- +goose Up
-- +goose StatementBegin
-- As in 0019, 0022 and 0023: billing-svc of the version before is at work while this runs.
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
    RAISE EXCEPTION '0025 did not get the tables of the ledger for itself: start again';
END $$;

INSERT INTO price (item, currency, amount) VALUES ('ai_unit', 'GRID', 1000000)
    ON CONFLICT (item) DO NOTHING;

-- What a hold is for. Those of this migration say 'ai'.
ALTER TABLE credit_hold ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'build';

CREATE TABLE IF NOT EXISTS ai_hold (
    build_id      TEXT        PRIMARY KEY REFERENCES credit_hold,
    workspace_id  UUID        NOT NULL,
    api_key       TEXT        NOT NULL,
    run_id        TEXT        NOT NULL,
    provider_id   UUID        NOT NULL,
    owner_user_id UUID        NOT NULL,
    ordered_by    UUID,       -- empty: nobody knows who the key belongs to
    used          INTEGER     NOT NULL DEFAULT 0 CHECK (used >= 0), -- the units of the calls that ended
    last_call_at  TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS ai_hold_of ON ai_hold (workspace_id, api_key, run_id);

-- One call: how much it holds, and what it has used. Nothing of what was asked or answered.
CREATE TABLE IF NOT EXISTS ai_call (
    call_id  TEXT        PRIMARY KEY CHECK (call_id ~ '^[0-9a-f]{32}$'),
    build_id TEXT        NOT NULL REFERENCES ai_hold ON DELETE CASCADE,
    held     INTEGER     NOT NULL CHECK (held > 0),
    used     INTEGER     CHECK (used BETWEEN 0 AND held), -- empty: it goes on
    began_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS ai_call_of ON ai_call (build_id);
CREATE INDEX IF NOT EXISTS ai_call_open ON ai_call (began_at) WHERE used IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS ai_call;
DROP TABLE IF EXISTS ai_hold;
DELETE FROM price WHERE item = 'ai_unit';
-- +goose StatementEnd
