-- +goose Up
-- +goose StatementBegin
-- Whoever builds on a Mac of their own has earned nothing. Until now such a row
-- kept the share, first with the same wallet on both sides, then with its
-- provider_wallet cleared.
UPDATE grid_build_settlement
   SET provider_share = 0
 WHERE settled_at IS NULL
   AND (provider_wallet IS NULL OR provider_wallet = customer_wallet);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1; -- a share can be computed again from consumed_atomic
-- +goose StatementEnd
