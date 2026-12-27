-- +goose Up
-- +goose StatementBegin
-- What an owner has answered to a version of the terms for owners, for all machines of this owner. A row is never
-- changed: it says who agreed to what and when. Of several answers to one version the last one counts.
--
-- IF NOT EXISTS: two replicas may start at the same time.
CREATE TABLE IF NOT EXISTS owner_terms (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_user_id  UUID NOT NULL,
    version        TEXT NOT NULL,
    yes            BOOLEAN NOT NULL,
    answered_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS owner_terms_owner_idx ON owner_terms (owner_user_id, version, id DESC);

-- Until now an owner accepted a text only with the question whether ioGrid checks a Mac.
INSERT INTO owner_terms (owner_user_id, version, yes, answered_at)
SELECT c.asked_by, c.terms_version, TRUE, MIN(c.asked_at)
  FROM build_checks c
 WHERE NOT EXISTS (SELECT 1 FROM owner_terms t WHERE t.owner_user_id = c.asked_by AND t.version = c.terms_version)
 GROUP BY c.asked_by, c.terms_version;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS owner_terms;
-- +goose StatementEnd
