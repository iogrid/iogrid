-- +goose Up
-- +goose StatementBegin
-- What the people who look after ioGrid do and whom they look at. A row is written before the act, and a second one
-- says how it ended. Rows are only added: nobody changes or deletes one, also not this service.
CREATE TABLE admin_acts (
    id   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    by   UUID        NOT NULL,
    -- The call, like "POST /credit/grants". Numbers of ours can be in it, an address of a person never.
    act  TEXT        NOT NULL CHECK (act <> '' AND length(act) <= 300),
    -- What the call said: the amount, the reason, the number of the account.
    said JSONB       NOT NULL
);
CREATE INDEX idx_admin_acts_by ON admin_acts (by, id);

CREATE TABLE admin_act_ends (
    act_id BIGINT PRIMARY KEY REFERENCES admin_acts (id),
    at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    status INT         NOT NULL
);

CREATE FUNCTION only_added() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
    RAISE EXCEPTION '% is only added to', TG_TABLE_NAME;
END
$f$;
CREATE TRIGGER only_added BEFORE UPDATE OR DELETE OR TRUNCATE ON admin_acts FOR EACH STATEMENT EXECUTE FUNCTION only_added();
CREATE TRIGGER only_added BEFORE UPDATE OR DELETE OR TRUNCATE ON admin_act_ends FOR EACH STATEMENT EXECUTE FUNCTION only_added();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS admin_act_ends;
DROP TABLE IF EXISTS admin_acts;
DROP FUNCTION IF EXISTS only_added();
-- +goose StatementEnd
