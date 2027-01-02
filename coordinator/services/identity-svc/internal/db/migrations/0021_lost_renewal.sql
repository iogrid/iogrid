-- +goose Up
-- not-only-adding: the index is made of a new and empty column, over a table that holds no row at the live server (counted 2 January 2027)
-- The answer to a renewal can be lost on its way. So the token that asked for it stays good until a newer one is used, for a week at most.
-- When it asks once more there are two newer ones, and nobody knows which of them has arrived: the other one is kept beside the newest.
ALTER TABLE sessions
    ADD COLUMN previous_refresh_hash TEXT,
    ADD COLUMN other_refresh_hash TEXT,
    ADD COLUMN rotated_at TIMESTAMPTZ;
CREATE INDEX sessions_previous_refresh_hash ON sessions (previous_refresh_hash) WHERE previous_refresh_hash IS NOT NULL;
CREATE INDEX sessions_other_refresh_hash ON sessions (other_refresh_hash) WHERE other_refresh_hash IS NOT NULL;

-- +goose Down
DROP INDEX sessions_other_refresh_hash;
DROP INDEX sessions_previous_refresh_hash;
ALTER TABLE sessions DROP COLUMN previous_refresh_hash, DROP COLUMN other_refresh_hash, DROP COLUMN rotated_at;
