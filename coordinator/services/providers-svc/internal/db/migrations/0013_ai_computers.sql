-- +goose Up
-- +goose StatementBegin
-- What a computer that runs ioGrid's own programs for AI natively says about itself (docs/adr/0019):
-- its graphics chip, and how long it needed for a few calls of our own. One row for each version of
-- iogridd, so that a version which is slower shows. The report is the JSON of store.AIReport.
--
-- IF NOT EXISTS: two replicas may start at the same time.
CREATE TABLE IF NOT EXISTS ai_computers (
    provider_id    UUID NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    version        TEXT NOT NULL,
    said_at        TIMESTAMPTZ NOT NULL,
    report         JSONB NOT NULL,
    PRIMARY KEY (provider_id, version)
);

-- Which models that write speech down a computer shall have, the first one first: an operator says it, for one
-- computer or, with no provider_id, for all that have no row of their own. Without any row iogridd decides.
CREATE TABLE IF NOT EXISTS ai_listeners (
    provider_id    UUID UNIQUE REFERENCES providers(id) ON DELETE CASCADE,
    models         TEXT[] NOT NULL,
    said_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS ai_listeners;
DROP TABLE IF EXISTS ai_computers;
-- +goose StatementEnd
