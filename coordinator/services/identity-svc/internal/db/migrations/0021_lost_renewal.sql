-- +goose Up
-- The answer to a renewal can be lost on its way. So the token that asked for it stays good until the new one is used, for a week at most.
ALTER TABLE sessions
    ADD COLUMN previous_refresh_hash TEXT,
    ADD COLUMN rotated_at TIMESTAMPTZ;
CREATE INDEX sessions_previous_refresh_hash ON sessions (previous_refresh_hash) WHERE previous_refresh_hash IS NOT NULL;

-- +goose Down
DROP INDEX sessions_previous_refresh_hash;
ALTER TABLE sessions DROP COLUMN previous_refresh_hash, DROP COLUMN rotated_at;
