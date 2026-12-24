-- +goose Up
-- +goose StatementBegin

-- Credit that a workspace pays its iOS builds from (docs/adr/0004-paying-for-builds.md).
-- Every amount is a whole number of 0.000000001 GRID. Only internal/ledger writes here.

CREATE TABLE IF NOT EXISTS price (
    item     TEXT PRIMARY KEY,
    currency TEXT NOT NULL CHECK (currency = 'GRID'),
    amount   BIGINT NOT NULL CHECK (amount > 0)
);
-- A new price is a new migration: no code changes this row, and an open hold keeps its price.
INSERT INTO price (item, currency, amount) VALUES ('ios_build_minute', 'GRID', 500000000)
    ON CONFLICT (item) DO NOTHING;

CREATE TABLE IF NOT EXISTS credit_account (
    workspace_id UUID PRIMARY KEY,
    currency     TEXT NOT NULL DEFAULT 'GRID' CHECK (currency = 'GRID'),
    available    BIGINT NOT NULL DEFAULT 0 CHECK (available >= 0),
    reserved     BIGINT NOT NULL DEFAULT 0 CHECK (reserved >= 0),
    frozen_at    TIMESTAMPTZ,
    frozen_why   TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- What changed the two amounts of an account. Their sums over the entries are the account.
CREATE TABLE IF NOT EXISTS credit_entry (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES credit_account (workspace_id),
    kind         TEXT NOT NULL CHECK (kind IN ('grant', 'reserve', 'close', 'refund', 'freeze', 'unfreeze')),
    reference    TEXT NOT NULL, -- the id of the grant, or of the build; of a freeze a new one
    available    BIGINT NOT NULL,
    reserved     BIGINT NOT NULL,
    who          TEXT NOT NULL,
    why          TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL,
    UNIQUE (kind, reference)
);
CREATE INDEX IF NOT EXISTS credit_entry_workspace ON credit_entry (workspace_id, id);

CREATE OR REPLACE FUNCTION credit_entry_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_at := clock_timestamp();
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'an entry of the ledger is never changed or removed';
END $$;
CREATE OR REPLACE TRIGGER credit_entry_row BEFORE INSERT OR UPDATE OR DELETE ON credit_entry
    FOR EACH ROW EXECUTE FUNCTION credit_entry_guard();
CREATE OR REPLACE TRIGGER credit_entry_all BEFORE TRUNCATE ON credit_entry
    FOR EACH STATEMENT EXECUTE FUNCTION credit_entry_guard();

CREATE TABLE IF NOT EXISTS credit_hold (
    build_id         TEXT PRIMARY KEY CHECK (build_id ~ '^[0-9a-f]{32}$'),
    workspace_id     UUID NOT NULL REFERENCES credit_account (workspace_id),
    api_key          TEXT NOT NULL DEFAULT '',
    price            BIGINT NOT NULL DEFAULT 0 CHECK (price >= 0), -- of one minute
    -- 0: nothing was ever reserved. Such a hold only keeps a late reserve out.
    reserved_minutes INTEGER NOT NULL DEFAULT 0 CHECK (reserved_minutes >= 0),
    charged_minutes  INTEGER NOT NULL DEFAULT 0 CHECK (charged_minutes BETWEEN 0 AND reserved_minutes),
    provider_id      UUID, -- the Mac
    reason           TEXT NOT NULL DEFAULT '', -- why reserve said no
    created_at       TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    closed_at        TIMESTAMPTZ, -- open as long as it is empty
    CHECK (closed_at IS NOT NULL OR (reserved_minutes > 0 AND charged_minutes = 0))
);
CREATE INDEX IF NOT EXISTS credit_hold_open ON credit_hold (created_at) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS credit_hold_workspace ON credit_hold (workspace_id, closed_at);

-- What an operator has to look at. One row for one thing, however often it is reported.
CREATE TABLE IF NOT EXISTS alarm (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind         TEXT NOT NULL,
    reference    TEXT NOT NULL,
    text         TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    mailed_at    TIMESTAMPTZ,
    mail_tries   INTEGER NOT NULL DEFAULT 0,
    mail_next_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at    TIMESTAMPTZ,
    closed_by    TEXT NOT NULL DEFAULT '',
    UNIQUE (kind, reference)
);
CREATE INDEX IF NOT EXISTS alarm_open ON alarm (id) WHERE closed_at IS NULL;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS alarm;
DROP TABLE IF EXISTS credit_hold;
DROP TABLE IF EXISTS credit_entry;
DROP FUNCTION IF EXISTS credit_entry_guard();
DROP TABLE IF EXISTS credit_account;
DROP TABLE IF EXISTS price;
-- +goose StatementEnd
