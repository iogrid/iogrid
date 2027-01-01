-- +goose Up
-- +goose StatementBegin
-- The customers whose VPN an administrator has stopped. A row stays when the stop is lifted or gets a new reason, so that
-- it can always be said who did it, when, and why. The one without an end counts.
CREATE TABLE vpn_stops (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer_id UUID        NOT NULL,
    reason      TEXT        NOT NULL,
    stopped_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    stopped_by  UUID        NOT NULL,
    ended_at    TIMESTAMPTZ,
    ended_by    UUID,
    CHECK ((ended_at IS NULL) = (ended_by IS NULL))
);
CREATE INDEX vpn_stops_of ON vpn_stops (customer_id, id);
CREATE UNIQUE INDEX vpn_stops_now ON vpn_stops (customer_id) WHERE ended_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_stops;
-- +goose StatementEnd
