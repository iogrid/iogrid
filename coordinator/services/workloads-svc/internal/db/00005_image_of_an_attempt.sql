-- +goose Up
-- +goose StatementBegin

-- A build that names no version runs with one of several images, and each Mac that gets it
-- has its own. Empty: the one that the build names. Pods of the release before leave it so.
ALTER TABLE workload_assignments ADD COLUMN IF NOT EXISTS image TEXT NOT NULL DEFAULT '';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE workload_assignments DROP COLUMN IF EXISTS image;
-- +goose StatementEnd
