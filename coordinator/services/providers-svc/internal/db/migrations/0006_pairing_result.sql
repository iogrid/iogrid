-- Which machine used a pairing token (#859), so that its owner can see what
-- became of the one install command. Empty for tokens used before this change.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE pairing_tokens ADD COLUMN consumed_by UUID;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE pairing_tokens DROP COLUMN consumed_by;
-- +goose StatementEnd
