-- +goose Up
-- +goose StatementBegin

-- An account at Google or Apple that somebody has removed from his user. It still
-- brings an address that is his, so without this row the next sign-in with it
-- would join it to him again.
CREATE TABLE removed_sign_ins (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       identifier_kind NOT NULL,
    subject    TEXT NOT NULL,
    removed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, kind, subject)
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP TABLE IF EXISTS removed_sign_ins;

-- +goose StatementEnd
