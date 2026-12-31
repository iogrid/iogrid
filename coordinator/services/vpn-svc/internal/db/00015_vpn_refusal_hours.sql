-- +goose Up
-- +goose StatementBegin
-- The same refusals as vpn_refusals, by the hour and without the place: whether the VPN reaches its goal is asked for the
-- last two hours. Kept for a month.
CREATE TABLE vpn_refusal_hours (
    hour  TIMESTAMPTZ NOT NULL,
    why   VARCHAR(32) NOT NULL,
    times BIGINT      NOT NULL,
    PRIMARY KEY (hour, why)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_refusal_hours;
-- +goose StatementEnd
