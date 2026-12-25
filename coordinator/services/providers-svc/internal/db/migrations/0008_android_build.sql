-- +goose Up
-- +goose StatementBegin
-- The machine can build Android apps and its owner has said yes to it (docs/adr/0007). A yes to
-- iOS builds is none to these. IF NOT EXISTS: two replicas may start at the same time.
ALTER TABLE providers ADD COLUMN IF NOT EXISTS android_build_enabled BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS android_build_enabled;
-- +goose StatementEnd
