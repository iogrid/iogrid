-- +goose Up
-- +goose StatementBegin
-- What the internet connection of a computer counts as is measured from now on: its network from the address that it calls from, and by
-- the addresses it had whether that one stays. asn and isp were the computer's own word, which counts no more.
--
-- lock_timeout: whoever waits for providers stops every sign of life of every machine behind him. So the new version ends
-- and starts again.
SET LOCAL lock_timeout = '5s';
-- not-only-adding: our program never sent the two and the version before does nothing with them, so this changes only what somebody made up; and the index is over addresses of some days, one or two for each computer
UPDATE providers SET asn = NULL, isp = NULL WHERE asn IS NOT NULL OR isp IS NOT NULL;

-- since is empty for an address from before we wrote them down. This is the day from which on we know of it.
ALTER TABLE provider_addresses ADD COLUMN IF NOT EXISTS noted_at TIMESTAMPTZ NOT NULL DEFAULT now();
CREATE INDEX IF NOT EXISTS provider_addresses_provider ON provider_addresses (provider_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS provider_addresses_provider;
ALTER TABLE provider_addresses DROP COLUMN IF EXISTS noted_at;
-- +goose StatementEnd
