-- +goose Up
-- +goose StatementBegin
-- The months without a limit that a customer has paid. used is a fingerprint of the secret that he paid with, so that
-- it counts once; billing-svc keeps another one of the same secret, and neither can be made from the other. The end is
-- a day and no time, because a time would say beside the books of billing-svc who has paid. The order of the rows would
-- say it too, so they are written anew every day (store.MixMonths).
CREATE TABLE vpn_months (
    used        TEXT PRIMARY KEY CHECK (used ~ '^[0-9a-f]{64}$'),
    customer_id UUID NOT NULL,
    ends_on     DATE NOT NULL -- the last day, of UTC
);
CREATE INDEX idx_vpn_months_customer ON vpn_months (customer_id, ends_on);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS vpn_months;
-- +goose StatementEnd
