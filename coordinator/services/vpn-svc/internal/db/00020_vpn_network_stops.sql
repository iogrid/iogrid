-- +goose Up
-- +goose StatementBegin
-- The networks from which no new free numbers come, because an administrator has stopped them. The address of a network can
-- be somebody's home, so a row goes when its stop is lifted or over. Who did it stands in the log of the administrators.
CREATE TABLE vpn_network_stops (
    network    TEXT        PRIMARY KEY,
    why        TEXT        NOT NULL,
    stopped_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    until      TIMESTAMPTZ -- without one, until somebody lifts it
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_network_stops;
-- +goose StatementEnd
