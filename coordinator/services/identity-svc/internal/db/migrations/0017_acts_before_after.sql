-- +goose Up
-- +goose StatementBegin
-- How the thing stood that an act of an administrator changes: before it, and after it has worked. NULL: a look, or
-- nobody could say. Only amounts, yes and no, and short words of ours, never a sentence or an address.
ALTER TABLE admin_acts ADD COLUMN before JSONB;
ALTER TABLE admin_act_ends ADD COLUMN after JSONB;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE admin_act_ends DROP COLUMN IF EXISTS after;
ALTER TABLE admin_acts DROP COLUMN IF EXISTS before;
-- +goose StatementEnd
