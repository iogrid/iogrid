-- +goose Up
-- +goose StatementBegin
-- How often on a day (UTC) a phone asked for a place and could not be connected, and why. Never who it was.
CREATE TABLE vpn_refusals (
    day    DATE        NOT NULL,
    region VARCHAR(32) NOT NULL, -- of one of our computers, or empty
    why    VARCHAR(32) NOT NULL,
    times  BIGINT      NOT NULL,
    PRIMARY KEY (day, region, why)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_refusals;
-- +goose StatementEnd
