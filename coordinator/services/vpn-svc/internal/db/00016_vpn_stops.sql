-- +goose Up
-- +goose StatementBegin
-- The customers whose VPN an administrator has stopped. The customer reads the reason. A row goes when it is lifted.
CREATE TABLE vpn_stops (
    customer_id UUID        PRIMARY KEY,
    reason      TEXT        NOT NULL,
    stopped_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_stops;
-- +goose StatementEnd
