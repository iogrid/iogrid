-- +goose Up
-- +goose StatementBegin
-- The second key of a connection, which a quantum computer does not open either (ADR 0025). The phone sends the public
-- half of a new ML-KEM-768 key, the computer at the other end answers with a secret that is closed with it. Neither lets
-- us know the key, and both are gone as soon as the phone has the answer. What stays is whether both ends use it.
ALTER TABLE vpn_sessions ADD COLUMN mlkem768_key TEXT;
ALTER TABLE vpn_sessions ADD COLUMN mlkem768_answer TEXT;
ALTER TABLE vpn_sessions ADD COLUMN mlkem768 BOOLEAN NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE vpn_sessions DROP COLUMN mlkem768;
ALTER TABLE vpn_sessions DROP COLUMN mlkem768_answer;
ALTER TABLE vpn_sessions DROP COLUMN mlkem768_key;
-- +goose StatementEnd
