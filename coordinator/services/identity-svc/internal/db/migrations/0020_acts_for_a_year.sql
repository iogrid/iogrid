-- +goose Up
-- +goose StatementBegin
-- What administrators did is kept for a year (store.PurgeActs). Until then nobody deletes a row, and nobody ever changes one.
CREATE FUNCTION kept_for_a_year() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
    IF OLD.at >= now() - interval '1 year' THEN
        RAISE EXCEPTION '% is only added to', TG_TABLE_NAME;
    END IF;
    RETURN OLD;
END
$f$;
DROP TRIGGER only_added ON admin_acts;
DROP TRIGGER only_added ON admin_act_ends;
CREATE TRIGGER only_added BEFORE UPDATE OR TRUNCATE ON admin_acts FOR EACH STATEMENT EXECUTE FUNCTION only_added();
CREATE TRIGGER only_added BEFORE UPDATE OR TRUNCATE ON admin_act_ends FOR EACH STATEMENT EXECUTE FUNCTION only_added();
CREATE TRIGGER kept_for_a_year BEFORE DELETE ON admin_acts FOR EACH ROW EXECUTE FUNCTION kept_for_a_year();
CREATE TRIGGER kept_for_a_year BEFORE DELETE ON admin_act_ends FOR EACH ROW EXECUTE FUNCTION kept_for_a_year();

-- As long stands who was stopped because of misuse: such a customer can be a number that was deleted (store.PurgeMisuse).
CREATE OR REPLACE FUNCTION misuse_only_added() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.note IN ('', OLD.note)
           AND (NEW.workspace_id IS NOT DISTINCT FROM OLD.workspace_id OR NEW.workspace_id IS NULL AND OLD.at < now() - interval '1 year')
           AND to_jsonb(NEW) - 'note' - 'workspace_id' = to_jsonb(OLD) - 'note' - 'workspace_id' THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION '% is only added to', TG_TABLE_NAME;
END
$f$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION misuse_only_added() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.note = '' AND to_jsonb(NEW) - 'note' = to_jsonb(OLD) - 'note' THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION '% is only added to', TG_TABLE_NAME;
END
$f$;
DROP TRIGGER IF EXISTS kept_for_a_year ON admin_acts;
DROP TRIGGER IF EXISTS kept_for_a_year ON admin_act_ends;
DROP FUNCTION IF EXISTS kept_for_a_year();
DROP TRIGGER IF EXISTS only_added ON admin_acts;
DROP TRIGGER IF EXISTS only_added ON admin_act_ends;
CREATE TRIGGER only_added BEFORE UPDATE OR DELETE OR TRUNCATE ON admin_acts FOR EACH STATEMENT EXECUTE FUNCTION only_added();
CREATE TRIGGER only_added BEFORE UPDATE OR DELETE OR TRUNCATE ON admin_act_ends FOR EACH STATEMENT EXECUTE FUNCTION only_added();
-- +goose StatementEnd
