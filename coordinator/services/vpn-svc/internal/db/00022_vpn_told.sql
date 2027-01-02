-- +goose Up
-- +goose StatementBegin
-- bytes_in and bytes_out are what was taken of a count: no more than a line carries in the time since the count before
-- it. told_in and told_out are what the computer has said, so the same number twice adds nothing. A row from before has 0
-- here, and everything of it was taken.
ALTER TABLE vpn_traffic
    ADD COLUMN told_in  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN told_out BIGINT NOT NULL DEFAULT 0;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE vpn_traffic DROP COLUMN IF EXISTS told_out, DROP COLUMN IF EXISTS told_in;
-- +goose StatementEnd
