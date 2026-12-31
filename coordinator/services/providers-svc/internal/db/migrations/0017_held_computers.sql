-- +goose Up
-- +goose StatementBegin
-- The computers that an administrator has stopped by hand: they get no new work and no new connection, and what runs
-- there goes to its end. A computer is its key and not its row, so removing it and adding it again, also to another
-- account, starts nothing. The reason is for its owner. Who changed it and when stands in audit_events.
--
-- IF NOT EXISTS: two replicas may start at the same time.
CREATE TABLE IF NOT EXISTS held_computers (
    public_key  BYTEA PRIMARY KEY,
    held_at     TIMESTAMPTZ NOT NULL,
    held_by     UUID NOT NULL,
    reason      TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS held_computers;
-- +goose StatementEnd
