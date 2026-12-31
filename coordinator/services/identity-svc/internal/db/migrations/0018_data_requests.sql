-- +goose Up
-- +goose StatementBegin
-- Somebody asks what we keep about them, or that we erase it: from the day it came to its end. A person who deletes
-- the account on the website has a row here as well. When the person is erased the row stays, with the number of an
-- account that leads to nobody, and shows that it was done and when.
CREATE TABLE data_requests (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID        NOT NULL REFERENCES users (id),
    wants      TEXT        NOT NULL CHECK (wants IN ('see', 'erase')),
    arrived_on DATE        NOT NULL,
    due_on     DATE        NOT NULL, -- one month later: the time that the law gives for the answer
    noted_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at   TIMESTAMPTZ,
    ended_how  TEXT CHECK (ended_how IN ('answered', 'erased', 'refused', 'withdrawn')),
    CHECK ((ended_at IS NULL) = (ended_how IS NULL))
);
CREATE UNIQUE INDEX data_requests_open ON data_requests (user_id, wants) WHERE ended_at IS NULL;
CREATE INDEX data_requests_newest ON data_requests (noted_at);

-- What was done about it, one row for each step.
CREATE TABLE data_request_steps (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id UUID        NOT NULL REFERENCES data_requests (id),
    at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    by         UUID,                 -- who looks after ioGrid and did it. NULL: the person, or nobody's hand
    what       TEXT        NOT NULL, -- one word, see store/requests.go
    note       TEXT        NOT NULL DEFAULT '' -- empty once the person is erased
);
CREATE INDEX data_request_steps_of ON data_request_steps (request_id, id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS data_request_steps;
DROP TABLE IF EXISTS data_requests;
-- +goose StatementEnd
