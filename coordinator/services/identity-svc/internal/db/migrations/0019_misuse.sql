-- +goose Up
-- +goose StatementBegin
-- Somebody tells us that ioGrid was misused: over which exit or with which order, and about when. Ninety days after the
-- end the row keeps only the dates, the number of the order and how it ended (store/misuse.go).
CREATE TABLE misuse_reports (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    arrived_on  DATE        NOT NULL,
    happened_at TIMESTAMPTZ NOT NULL,             -- about when, as they say
    address     INET,                             -- the exit that they saw
    port        INT CHECK (port BETWEEN 1 AND 65535),
    order_id    UUID,                             -- or the order
    mail        TEXT        NOT NULL DEFAULT '',  -- who told us. Empty: they gave no address, or it is forgotten
    says        TEXT        NOT NULL DEFAULT '',
    noted_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at    TIMESTAMPTZ,
    ended_how   TEXT CHECK (ended_how IN ('answered', 'nothing')),
    CHECK ((ended_at IS NULL) = (ended_how IS NULL)),
    CHECK (address IS NOT NULL OR order_id IS NOT NULL OR ended_at IS NOT NULL)
);
CREATE INDEX misuse_reports_newest ON misuse_reports (noted_at);

-- What was done about it, one row for each step.
CREATE TABLE misuse_steps (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    report_id    UUID        NOT NULL REFERENCES misuse_reports (id),
    at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    by           UUID        NOT NULL,
    what         TEXT        NOT NULL, -- one word, see store/misuse.go
    note         TEXT        NOT NULL DEFAULT '',
    machine_id   UUID,                 -- the computer that was stopped
    workspace_id UUID                  -- the customer who was stopped
);
CREATE INDEX misuse_steps_of ON misuse_steps (report_id, id);

-- Steps are only added. The words of one can be emptied, because a person can be in them who has to be forgotten.
CREATE FUNCTION misuse_only_added() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.note = '' AND to_jsonb(NEW) - 'note' = to_jsonb(OLD) - 'note' THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION '% is only added to', TG_TABLE_NAME;
END
$f$;
CREATE TRIGGER only_added BEFORE UPDATE OR DELETE ON misuse_steps FOR EACH ROW EXECUTE FUNCTION misuse_only_added();
CREATE TRIGGER never_emptied BEFORE TRUNCATE ON misuse_steps FOR EACH STATEMENT EXECUTE FUNCTION misuse_only_added();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS misuse_steps;
DROP TABLE IF EXISTS misuse_reports;
DROP FUNCTION IF EXISTS misuse_only_added();
-- +goose StatementEnd
