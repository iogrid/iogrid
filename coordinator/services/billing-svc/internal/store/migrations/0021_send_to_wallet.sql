-- A customer sends GRID from his balance to his own wallet (docs/adr/0004-paying-for-builds.md,
-- section 9). What he sends is a payout like that of an owner, in owner_payout, and goes the
-- same way: payout-svc signs it, follows it on the chain, and it ends paid or returned. It has
-- no builds. It stands on an entry of the ledger, which takes it off the balance when it is made.

-- +goose Up
-- +goose StatementBegin

-- The version before books and pays meanwhile. The account first, as every booking takes it, then
-- its entries, then the payouts: who books waits at the account and holds nothing yet.
LOCK TABLE credit_account IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE credit_entry IN ACCESS EXCLUSIVE MODE;
LOCK TABLE owner_payout IN SHARE ROW EXCLUSIVE MODE;

ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'topup', 'takeback', 'reserve', 'close', 'refund', 'freeze', 'unfreeze', 'send', 'send_back'));

-- One row for each time that somebody sent. The entries 'send' and 'send_back' have its id as
-- their reference, so it leaves the balance once and comes back at most once.
CREATE TABLE IF NOT EXISTS wallet_send (
    id           UUID   PRIMARY KEY, -- made by his page, so the same press of the button is one transfer
    workspace_id UUID   NOT NULL REFERENCES credit_account (workspace_id),
    payout_id    UUID   NOT NULL UNIQUE REFERENCES owner_payout (id), -- whose owner is the one who sends
    amount       BIGINT NOT NULL CHECK (amount >= 1000000000)
);
CREATE INDEX IF NOT EXISTS wallet_send_workspace ON wallet_send (workspace_id);
DROP TRIGGER IF EXISTS payout_kept ON wallet_send;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON wallet_send FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON wallet_send;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON wallet_send FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- Whether a payout is what somebody sent, word for word: its amount left the balance of the
-- workspace, did not come back, and it has no builds.
CREATE OR REPLACE FUNCTION wallet_send_fits(payout UUID) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM wallet_send s
          JOIN owner_payout p ON p.id = s.payout_id AND p.amount = s.amount
          JOIN credit_entry e ON e.kind = 'send' AND e.reference = s.id::text
                             AND e.workspace_id = s.workspace_id AND e.available = -s.amount AND e.reserved = 0
         WHERE s.payout_id = payout
           AND NOT EXISTS (SELECT 1 FROM credit_entry b WHERE b.kind = 'send_back' AND b.reference = s.id::text)
           AND NOT EXISTS (SELECT 1 FROM owner_payout_item i WHERE i.payout_id = payout))
$$;

-- As in 0013: at the end of the transaction the amount of a payout is the sum of its builds, or
-- else what left a balance.
CREATE OR REPLACE FUNCTION payout_sum() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    p owner_payout;
BEGIN
    IF TG_TABLE_NAME = 'owner_payout' THEN
        SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.id;
    ELSE
        SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.payout_id;
    END IF;
    IF EXISTS (SELECT 1 FROM wallet_send s WHERE s.payout_id = p.id) THEN
        IF NOT wallet_send_fits(p.id) THEN
            RAISE EXCEPTION 'payout %: it is not what left the balance', p.id;
        END IF;
    ELSIF p.amount IS DISTINCT FROM (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = p.id) THEN
        RAISE EXCEPTION 'payout %: its amount is not the sum of its builds', p.id;
    END IF;
    RETURN NULL;
END $$;

-- As in 0013, and what was sent comes back to the balance: in the same transaction, whoever gives
-- the payout back, and once, for a payout ends once and an entry stands once.
CREATE OR REPLACE FUNCTION payout_give_back() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    s wallet_send;
BEGIN
    UPDATE owner_payout_item SET held = false WHERE payout_id = NEW.id;
    SELECT * INTO s FROM wallet_send WHERE payout_id = NEW.id;
    IF FOUND THEN
        UPDATE credit_account SET available = available + s.amount, updated_at = now() WHERE workspace_id = s.workspace_id;
        INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why)
        VALUES (s.workspace_id, 'send_back', s.id::text, s.amount, 0, 'ledger', NEW.return_reason);
    END IF;
    RETURN NULL;
END $$;

-- As in 0015. The account comes before the payout, as for everybody who books.
CREATE OR REPLACE FUNCTION payout_return(payout UUID, reason TEXT) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path FROM CURRENT AS $$
    SELECT 1 FROM credit_account WHERE workspace_id = (SELECT workspace_id FROM wallet_send WHERE payout_id = payout) FOR UPDATE;
    UPDATE owner_payout SET returned_at = now(), return_reason = reason WHERE id = payout;
$$;

-- As in 0019, and what somebody sent is signed only while it fits and his workspace is not frozen.
CREATE OR REPLACE FUNCTION payout_attempt_new() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path FROM CURRENT AS $$
DECLARE
    p owner_payout;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('payout_attempt', 0));
    SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.payout_id FOR UPDATE;
    IF p.paid_at IS NOT NULL OR p.returned_at IS NOT NULL OR NEW.outcome <> ''
       OR NEW.sent_at IS NOT NULL OR NEW.missed_at IS NOT NULL
       OR NEW.wallet <> p.wallet OR NEW.amount <> p.amount THEN
        RAISE EXCEPTION 'payout %: this is not what was approved', p.id;
    END IF;
    IF EXISTS (SELECT 1 FROM wallet_send s WHERE s.payout_id = p.id) THEN
        IF NOT wallet_send_fits(p.id) THEN
            RAISE EXCEPTION 'payout %: it is not what left the balance', p.id;
        END IF;
        IF EXISTS (SELECT 1 FROM wallet_send s JOIN credit_account a USING (workspace_id)
                    WHERE s.payout_id = p.id AND a.frozen_at IS NOT NULL) THEN
            RAISE EXCEPTION 'payout %: the credit that it comes from is frozen', p.id;
        END IF;
    ELSIF p.amount IS DISTINCT FROM (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = p.id AND i.held)
       OR EXISTS (
           SELECT 1 FROM owner_payout_item i
             LEFT JOIN earning e ON e.build_id = i.build_id AND e.part = i.part
             LEFT JOIN credit_hold h ON h.build_id = i.build_id
            WHERE i.payout_id = p.id
              -- 85 is the share of ADR 0009. A larger one needs a migration, on purpose.
              AND NOT coalesce(i.held AND e.owner_user_id = p.owner_user_id AND e.ordered_by <> e.owner_user_id
                  AND e.reversed_at IS NULL AND e.payable_from <= now() AND e.network = p.network AND e.share <= 85
                  AND e.amount = i.amount AND e.charged = h.price * e.minutes, false))
       OR EXISTS (
           SELECT 1 FROM credit_hold h
            WHERE h.build_id IN (SELECT i.build_id FROM owner_payout_item i WHERE i.payout_id = p.id)
              AND (SELECT sum(e.minutes) FROM earning e WHERE e.build_id = h.build_id)
                  > greatest(h.charged_minutes, h.earned_minutes)) THEN
        RAISE EXCEPTION 'payout %: its builds do not add up', p.id;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM payout_wallet_now w
                    WHERE w.owner_user_id = p.owner_user_id AND w.network = p.network AND w.wallet = p.wallet AND w.usable) THEN
        RAISE EXCEPTION 'payout %: this is not the wallet of its owner', p.id;
    END IF;
    IF (SELECT s.stopped FROM owner_payout_stop s WHERE s.owner_user_id = p.owner_user_id ORDER BY s.id DESC LIMIT 1) THEN
        RAISE EXCEPTION 'payout %: the payouts of its owner are stopped', p.id;
    END IF;
    IF NEW.opens AND EXISTS (
        SELECT 1 FROM payout_attempt a JOIN owner_payout o ON o.id = a.payout_id
         WHERE o.owner_user_id = p.owner_user_id AND a.opens AND a.outcome IN ('', 'paid')
           AND a.created_at > now() - interval '30 days') THEN
        RAISE EXCEPTION 'payout %: an account was opened for this owner less than 30 days ago', p.id;
    END IF;
    RETURN NEW;
END $$;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The version before runs with this one in place. Without it, what somebody sent would look like
-- credit that went nowhere.
DO $$ BEGIN
    RAISE EXCEPTION '0021 is not taken back: the version before runs with it';
END $$;
-- +goose StatementEnd
