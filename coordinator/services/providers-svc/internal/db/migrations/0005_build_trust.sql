-- +goose Up
-- +goose StatementBegin
-- An administrator marks a Mac as trusted: only such a Mac gets builds with
-- private code or secrets (docs/adr/0003-ios-build-delivery.md).
--
-- The mark holds for the key that the Mac had at that moment. Pairing finds the
-- row of a machine by its name too, so another machine of the same owner can take
-- the row over, with a new key; that one is not trusted.
--
-- IF NOT EXISTS: two replicas may start at the same time.
ALTER TABLE providers
    ADD COLUMN IF NOT EXISTS build_trusted_at  TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS build_trusted_by  UUID,
    ADD COLUMN IF NOT EXISTS build_trusted_key BYTEA;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers
    DROP COLUMN IF EXISTS build_trusted_at,
    DROP COLUMN IF EXISTS build_trusted_by,
    DROP COLUMN IF EXISTS build_trusted_key;
-- +goose StatementEnd
