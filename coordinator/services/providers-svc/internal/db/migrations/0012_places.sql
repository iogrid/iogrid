-- +goose Up
-- +goose StatementBegin
-- The computer has a safe place for customers' programs and its owner lets it work for others
-- (docs/adr/0014), his own yes to the use of his line, and its graphics cards: name, memory_mib,
-- driver, and cannot, one sentence for the owner why no program gets the card.
--
-- IF NOT EXISTS: two replicas may start at the same time.
ALTER TABLE providers ADD COLUMN IF NOT EXISTS program_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS internet_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE providers ADD COLUMN IF NOT EXISTS cards JSONB NOT NULL DEFAULT '[]'::jsonb;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE providers DROP COLUMN IF EXISTS cards;
ALTER TABLE providers DROP COLUMN IF EXISTS internet_enabled;
ALTER TABLE providers DROP COLUMN IF EXISTS program_enabled;
-- +goose StatementEnd
