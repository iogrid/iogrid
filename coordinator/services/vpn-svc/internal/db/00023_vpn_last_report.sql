-- +goose Up
-- +goose StatementBegin
-- When the last report of the computer in this hour came, also one with nothing in it: a computer whose program has just
-- begun anew has nobody to tell of, and is not silent. NULL: nobody knows.
ALTER TABLE vpn_traffic_hours ADD COLUMN last_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE vpn_traffic_hours DROP COLUMN IF EXISTS last_at;
-- +goose StatementEnd
