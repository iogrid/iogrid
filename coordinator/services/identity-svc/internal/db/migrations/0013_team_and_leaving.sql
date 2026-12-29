-- +goose Up
-- +goose StatementBegin

-- 0013 and 0014 go live in one release, in this order: goose refuses a database that has 0014 without
-- 0013. What was live before may go on with a database that has both: they only add.

-- Somebody who deletes the account. For seven days it can be taken back and nothing changes; then
-- the account is ended for good, in steps that can each be done again (store/leaving.go).
CREATE TABLE leavings (
    user_id   UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    asked_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    ends_at   TIMESTAMPTZ NOT NULL,                          -- until then it can be taken back
    gives_up  BIGINT NOT NULL DEFAULT 0 CHECK (gives_up >= 0), -- the balance that the person has given up, in the smallest unit
    held      TEXT NOT NULL DEFAULT '',                      -- what stood in the way at the end, one word
    next_at   TIMESTAMPTZ NOT NULL,                          -- when it is looked at again
    begun_at  TIMESTAMPTZ,                                   -- from here on it cannot be taken back
    erased_at TIMESTAMPTZ                                    -- this service has forgotten the person
);
CREATE INDEX leavings_next_at ON leavings (next_at);

-- The invitation of a colleague has put the address on the list of the invited. It goes off again
-- when the invitation is taken back.
ALTER TABLE workspace_invites ADD COLUMN opened_door BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX workspace_invites_by ON workspace_invites (invited_by, created_at);
CREATE INDEX workspace_invites_open ON workspace_invites (invitee_email) WHERE consumed_at IS NULL;

-- An address that a team has put on the list, and not ioGrid. Whoever has it opens ioGrid for nobody
-- else. It stands here and not at the invitation, which goes with whoever has written it.
ALTER TABLE invited_addresses ADD COLUMN by_team BOOLEAN NOT NULL DEFAULT FALSE;

-- When somebody was asked into a team of this owner, and not who: an invitation that was taken back
-- counts for the limit as well. A row is good for 30 days.
CREATE TABLE asked_in (
    owner_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    asked_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX asked_in_owner ON asked_in (owner_user_id, asked_at);

-- Who has made an API key. The key itself lies in billing-svc, which knows no people. When its maker
-- is in the team no more, or only looks, the key has to end; then its row goes.
CREATE TABLE key_makers (
    key_id       UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    made_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX key_makers_member ON key_makers (workspace_id, user_id);

-- Addresses that somebody has given up here, with the account or alone. The website asks for them and
-- forgets its own row. Only what stands here goes there: an address that nobody here knows can belong
-- to somebody who has not signed in since the website asks this service, and the row there has the id
-- of their computers. The hash is no secret, so a row is good for 30 days.
CREATE TABLE gone_addresses (
    sha256  BYTEA PRIMARY KEY,                               -- of the address in small letters
    gone_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP TABLE IF EXISTS gone_addresses;
DROP TABLE IF EXISTS key_makers;
DROP TABLE IF EXISTS asked_in;
ALTER TABLE invited_addresses DROP COLUMN IF EXISTS by_team;
DROP INDEX IF EXISTS workspace_invites_open;
DROP INDEX IF EXISTS workspace_invites_by;
ALTER TABLE workspace_invites DROP COLUMN IF EXISTS opened_door;
DROP TABLE IF EXISTS leavings;

-- +goose StatementEnd
