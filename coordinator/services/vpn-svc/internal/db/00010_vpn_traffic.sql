-- +goose Up
-- +goose StatementBegin
-- What the computer at the other end of a connection has measured. It says how much has gone through since its
-- program was started (run), so a report that comes twice, late or never changes nothing: of each run the largest
-- number counts, and a connection has the sum of its runs. Never what somebody visits: only how much.
CREATE TABLE vpn_traffic (
    session_id   UUID        NOT NULL,
    provider_id  UUID        NOT NULL,
    run          UUID        NOT NULL,
    bytes_in     BIGINT      NOT NULL CHECK (bytes_in >= 0),
    bytes_out    BIGINT      NOT NULL CHECK (bytes_out >= 0),
    handshake_at TIMESTAMPTZ,
    first_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, provider_id, run)
);
CREATE INDEX idx_vpn_traffic_last ON vpn_traffic (last_at);

-- The same by the hour: what each report has added.
CREATE TABLE vpn_traffic_hours (
    hour        TIMESTAMPTZ NOT NULL,
    provider_id UUID        NOT NULL,
    bytes_in    BIGINT      NOT NULL DEFAULT 0,
    bytes_out   BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (hour, provider_id)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_traffic_hours;
DROP TABLE IF EXISTS vpn_traffic;
-- +goose StatementEnd
