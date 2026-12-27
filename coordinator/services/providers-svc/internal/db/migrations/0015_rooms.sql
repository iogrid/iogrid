-- +goose Up
-- +goose StatementBegin
-- What a computer has shown of itself, and the rooms that got a pass for it (docs/contracts/room-v1.md,
-- docs/adr/0021). Nothing writes here yet. 0014 is taken on another branch.
--
-- The last good proof of a computer, and the last one that was refused. This may help to choose a computer. It
-- never opens a key: that needs a pass, which is made from a proof of the same minute.
--
-- IF NOT EXISTS: two replicas may start at the same time.
CREATE TABLE IF NOT EXISTS proofs (
    provider_id    UUID PRIMARY KEY REFERENCES providers(id) ON DELETE CASCADE,
    kind           TEXT,
    level          TEXT CHECK (level IN ('sealed', 'encrypted-memory')),
    version        TEXT,
    shown_at       TIMESTAMPTZ,
    refused_at     TIMESTAMPTZ,
    refused_kind   TEXT,
    refused_why    TEXT
);

-- What a proof has to cover, so that it is new. Good once and for two minutes; one for each run. Only the
-- SHA-256 of it is kept.
CREATE TABLE IF NOT EXISTS room_challenges (
    provider_id    UUID NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    run            TEXT NOT NULL,
    sha256         BYTEA NOT NULL,
    made_at        TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_id, run)
);
CREATE INDEX IF NOT EXISTS room_challenges_made_idx ON room_challenges (made_at);

-- One room for each run, for good: neither its key nor its level changes, and one that was not renewed in time
-- does not come back. No customer and nothing of the content stands here. A row goes away 30 days after its
-- last pass.
CREATE TABLE IF NOT EXISTS rooms (
    run            TEXT PRIMARY KEY,
    provider_id    UUID NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    order_id       TEXT NOT NULL,
    public_key     BYTEA NOT NULL,
    level          TEXT NOT NULL CHECK (level IN ('standard', 'sealed', 'encrypted-memory')),
    checked        BOOLEAN NOT NULL,
    version        TEXT NOT NULL,
    opened_at      TIMESTAMPTZ NOT NULL,
    until          TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS rooms_until_idx ON rooms (until);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS rooms;
DROP TABLE IF EXISTS room_challenges;
DROP TABLE IF EXISTS proofs;
-- +goose StatementEnd
