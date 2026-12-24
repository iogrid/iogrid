-- Keep only the SHA-256 of a pairing token (#859).
--
-- Whoever read this table could use an open token to pair a machine to another
-- person's account. The store now looks a token up by its hash, so the tokens
-- issued before this change keep working.

-- +goose Up
-- +goose StatementBegin

UPDATE pairing_tokens
   SET token = encode(sha256(convert_to(token, 'UTF8')), 'hex');

COMMENT ON COLUMN pairing_tokens.token IS 'SHA-256 of the token, lower-case hex';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

-- A hash cannot be turned back, and the older program would take it for the
-- token itself: open ones are removed.
DELETE FROM pairing_tokens WHERE consumed_at IS NULL;
COMMENT ON COLUMN pairing_tokens.token IS NULL;

-- +goose StatementEnd
