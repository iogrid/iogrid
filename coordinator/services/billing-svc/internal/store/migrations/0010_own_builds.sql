-- +goose Up
-- +goose StatementBegin
-- Whoever builds on a Mac of their own has earned nothing. Until now such a row
-- kept the share and had its provider_wallet cleared instead.
UPDATE grid_build_settlement
   SET provider_share = 0
 WHERE provider_wallet IS NULL AND settled_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1; -- the shares are not coming back
-- +goose StatementEnd
