-- +goose Up
-- +goose StatementBegin
-- Since when its owner has paused the machine on the website. A pause that he has made at the machine
-- itself is not here: it ends only there.
--
-- IF NOT EXISTS: two replicas may start at the same time.
ALTER TABLE providers ADD COLUMN IF NOT EXISTS paused_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS paused_at;
-- +goose StatementEnd
