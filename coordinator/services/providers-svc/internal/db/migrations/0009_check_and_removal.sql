-- +goose Up
-- +goose StatementBegin
-- An owner asks ioGrid to check his Mac, and accepts the terms for owners with it. Each question
-- is a row of its own: which text he accepted and when has to stay, also after a no and a new
-- question. The answer is the mark of an administrator, see build_trusted_at. Without
-- answered_at the question is open, and a machine has one open question at a time.
--
-- IF NOT EXISTS: two replicas may start at the same time.
CREATE TABLE IF NOT EXISTS build_checks (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_id    UUID NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    asked_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    asked_by       UUID NOT NULL,
    terms_version  TEXT NOT NULL,
    answered_at    TIMESTAMPTZ,
    answered_by    UUID,
    answer         BOOLEAN,
    reason         TEXT
);
CREATE INDEX IF NOT EXISTS build_checks_provider_idx ON build_checks (provider_id, asked_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS build_checks_one_open ON build_checks (provider_id) WHERE answered_at IS NULL;

-- When its owner removed the machine. This is no status: a machine that ioGrid has stopped stays
-- stopped when its owner removes it and adds it again.
ALTER TABLE providers ADD COLUMN IF NOT EXISTS removed_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS removed_at;
DROP TABLE IF EXISTS build_checks;
-- +goose StatementEnd
