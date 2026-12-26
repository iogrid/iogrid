-- +goose Up
-- +goose StatementBegin
-- Which version of iogridd we want on the machines (docs/adr/0012). Each change is a row of its
-- own and stays: who, when, why. The newest row of a version and a way counts; one with no share
-- and no machine takes it back.
--
-- IF NOT EXISTS: two replicas may start at the same time.
CREATE TABLE IF NOT EXISTS program_orders (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    ordered_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ordered_by     UUID NOT NULL,
    reason         TEXT NOT NULL,
    version        TEXT NOT NULL,
    way            TEXT NOT NULL CHECK (way IN ('offer', 'self', 'must')),
    share          INTEGER NOT NULL CHECK (share BETWEEN 0 AND 100),
    machines       UUID[] NOT NULL DEFAULT '{}',
    every_system   BOOLEAN NOT NULL DEFAULT FALSE,
    due            TIMESTAMPTZ,
    at_once        BOOLEAN NOT NULL DEFAULT FALSE,
    what           TEXT NOT NULL DEFAULT '',
    insisted       BOOLEAN NOT NULL DEFAULT FALSE
);

-- The last word of the program of a machine about itself, and what its owner wants of it.
CREATE TABLE IF NOT EXISTS programs (
    provider_id    UUID PRIMARY KEY REFERENCES providers(id) ON DELETE CASCADE,
    said_at        TIMESTAMPTZ,
    changed_at     TIMESTAMPTZ,
    version        TEXT NOT NULL DEFAULT '',
    can            BOOLEAN NOT NULL DEFAULT FALSE,
    state          TEXT NOT NULL DEFAULT '',
    wanted         TEXT NOT NULL DEFAULT '',
    customers      INTEGER NOT NULL DEFAULT 0,
    why            TEXT NOT NULL DEFAULT '',
    pressed        TEXT NOT NULL DEFAULT '',
    always         BOOLEAN NOT NULL DEFAULT FALSE
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS programs;
DROP TABLE IF EXISTS program_orders;
-- +goose StatementEnd
