-- +goose Up
-- +goose StatementBegin
-- A paid month is for several devices (ADR 0004, section 10). Each has a row of its own, and used is then a fingerprint of
-- the secret and of the place, so no row says which other ones are of the same month. off_at is set when a device is
-- taken off: its row stays, or the same month could be opened anew. kind is what the app calls itself ('iphone'), for the
-- list from which somebody takes one off.
ALTER TABLE vpn_months
    ADD COLUMN off_at TIMESTAMPTZ,
    ADD COLUMN kind   TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Whoever was taken off would have the month again. The row stays: it says that the secret is used up.
UPDATE vpn_months SET customer_id = gen_random_uuid() WHERE off_at IS NOT NULL;
ALTER TABLE vpn_months DROP COLUMN IF EXISTS kind, DROP COLUMN IF EXISTS off_at;
-- +goose StatementEnd
