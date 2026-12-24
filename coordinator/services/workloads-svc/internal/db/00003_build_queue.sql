-- +goose Up
-- ADR 0003: Macs fetch their builds from one queue.
--   given_back     how many Macs began the build and disappeared (at most one: the
--                  second time the build fails)
--   not_begun      how many had it and could not begin
--   given_back_at  when either happened last; from then on it waits anew
--   build_macs     what each Mac said in its last poll, so that every replica can
--                  tell which one may take a build, and why a build waits
--
-- Additive: the previous release names its columns, so old and new pods can run
-- side by side.
ALTER TABLE workloads
    ADD COLUMN IF NOT EXISTS given_back    INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS not_begun     INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS given_back_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS build_macs (
    provider_id   TEXT PRIMARY KEY,
    -- From the poll.
    protocol      INTEGER     NOT NULL DEFAULT 0,
    native        BOOLEAN     NOT NULL DEFAULT FALSE,
    max_builds    INTEGER     NOT NULL DEFAULT 0,
    cannot_build  TEXT        NOT NULL DEFAULT '',
    cannot_fetch  TEXT        NOT NULL DEFAULT '', -- why it can load no other image than these
    images        TEXT[]      NOT NULL DEFAULT '{}',
    cannot_start  TEXT[]      NOT NULL DEFAULT '{}', -- images with which it begins no build now
    last_poll_at  TIMESTAMPTZ,
    -- From providers-svc, at that poll.
    trusted       BOOLEAN     NOT NULL DEFAULT FALSE,
    owner_user_id TEXT        NOT NULL DEFAULT '',
    -- From the dispatch stream: the major version, 0 if unknown.
    macos         INTEGER     NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE IF EXISTS build_macs;
ALTER TABLE workloads
    DROP COLUMN IF EXISTS given_back,
    DROP COLUMN IF EXISTS not_begun,
    DROP COLUMN IF EXISTS given_back_at;
