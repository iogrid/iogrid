-- What an owner has earned goes by itself into the balance of his own workspace, and pays there
-- for phones and builds or leaves by "Send to my own wallet" (docs/adr/0009-providers-earn.md,
-- section 11). It is a payout that never leaves this database: approved, with its builds, and
-- paid in the transaction that raises the balance. So a part of an earning has one place where
-- it can be taken, owner_payout_item, whoever takes it: this version, the one before, or a payout
-- to a wallet.

-- +goose Up
-- +goose StatementBegin
-- As in 0019 and 0022: billing-svc of the version before is at work while this runs. It waits for
-- its tables in short tries and gives way, so that nobody waits long for it either.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE credit_account, earning_now, payout_wallet_now, credit_hold, credit_entry, earning,
                       owner_payout, owner_payout_item IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0023 did not get the tables of the ledger for itself: start again';
END $$;

ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'topup', 'takeback', 'reserve', 'close', 'refund', 'freeze', 'unfreeze', 'send', 'send_back', 'storage', 'earned'));
CREATE INDEX IF NOT EXISTS credit_entry_earned ON credit_entry (workspace_id, id) WHERE kind = 'earned';

-- Where the earnings of an owner go. The newest word counts; without one it is his balance.
CREATE TABLE IF NOT EXISTS earning_choice (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_user_id UUID NOT NULL,
    goes_to       TEXT NOT NULL CHECK (goes_to IN ('balance', 'wallet')),
    at            TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS earning_choice_owner ON earning_choice (owner_user_id, id DESC);
DROP TRIGGER IF EXISTS payout_kept ON earning_choice;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON earning_choice FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON earning_choice;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON earning_choice FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- Whoever has set a wallet so far did it to be paid there: that stays until he says otherwise.
INSERT INTO earning_choice (owner_user_id, goes_to)
SELECT DISTINCT w.owner_user_id, 'wallet'
  FROM payout_wallet_now w
 WHERE NOT EXISTS (SELECT FROM earning_choice c WHERE c.owner_user_id = w.owner_user_id);

-- Earnings that went into a balance. The payout has the owner, the amount and the builds.
CREATE TABLE IF NOT EXISTS earning_credit (
    payout_id    UUID PRIMARY KEY REFERENCES owner_payout (id),
    workspace_id UUID NOT NULL REFERENCES credit_account (workspace_id),
    amount       BIGINT NOT NULL CHECK (amount > 0)
);
CREATE INDEX IF NOT EXISTS earning_credit_workspace ON earning_credit (workspace_id);
DROP TRIGGER IF EXISTS payout_kept ON earning_credit;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON earning_credit FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON earning_credit;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON earning_credit FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- As in 0013, but for the word 'balance' in the place of a wallet: such a payout is paid from its
-- first moment and has no signature, for nothing goes over the chain. No wallet has that name: an
-- address has 32 bytes, and its alphabet no l.
DO $$
DECLARE
    old TEXT;
BEGIN
    FOR old IN SELECT conname FROM pg_constraint
                WHERE conrelid = 'owner_payout'::regclass AND contype = 'c'
                  AND pg_get_constraintdef(oid) LIKE '%signature IS NULL%'
    LOOP
        EXECUTE format('ALTER TABLE owner_payout DROP CONSTRAINT %I', old);
    END LOOP;
END $$;
ALTER TABLE owner_payout ADD CONSTRAINT owner_payout_signature
    CHECK (CASE WHEN wallet = 'balance' THEN paid_at IS NOT NULL AND signature IS NULL
                ELSE (paid_at IS NULL) = (signature IS NULL) END);

-- As in 0019. A part goes into a payout that is open, or into one that is a credit from its start.
CREATE OR REPLACE FUNCTION payout_item_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    p owner_payout;
    e earning;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        SELECT * INTO STRICT p FROM owner_payout WHERE id = OLD.payout_id;
        IF NOT OLD.held OR NEW.held OR p.returned_at IS NULL
           OR (NEW.payout_id, NEW.build_id, NEW.part, NEW.amount) IS DISTINCT FROM (OLD.payout_id, OLD.build_id, OLD.part, OLD.amount) THEN
            RAISE EXCEPTION 'payout %: its builds stay as they are', OLD.payout_id;
        END IF;
        RETURN NEW;
    END IF;
    SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.payout_id FOR UPDATE;
    SELECT * INTO STRICT e FROM earning WHERE build_id = NEW.build_id AND part = NEW.part FOR UPDATE;
    IF NOT NEW.held OR p.returned_at IS NOT NULL
       OR p.paid_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM earning_credit c WHERE c.payout_id = p.id)
       OR e.owner_user_id IS DISTINCT FROM p.owner_user_id OR e.amount <> NEW.amount OR e.network <> p.network
       OR NOT EXISTS (SELECT 1 FROM earning_now n
                       WHERE n.build_id = NEW.build_id AND n.part = NEW.part AND n.state = 'payable') THEN
        RAISE EXCEPTION 'payout %: build %, part % is not payable to this owner', NEW.payout_id, NEW.build_id, NEW.part;
    END IF;
    RETURN NEW;
END $$;

-- Whether a payout is earnings that went into a balance, word for word: the balance of the
-- workspace got its amount, once, and the amount is the sum of its builds.
CREATE OR REPLACE FUNCTION earning_credit_fits(payout UUID) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM earning_credit c
          JOIN owner_payout p ON p.id = c.payout_id AND p.amount = c.amount AND p.wallet = 'balance'
          JOIN credit_entry e ON e.kind = 'earned' AND e.reference = c.payout_id::text
                             AND e.workspace_id = c.workspace_id AND e.available = c.amount AND e.reserved = 0
         WHERE c.payout_id = payout
           AND c.amount = (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = payout AND i.held)
           AND NOT EXISTS (SELECT 1 FROM wallet_send s WHERE s.payout_id = payout))
$$;

-- As in 0021, and a payout to a balance is one that fits, seen from both sides.
CREATE OR REPLACE FUNCTION payout_sum() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    p owner_payout;
BEGIN
    IF TG_TABLE_NAME = 'owner_payout' THEN
        SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.id;
    ELSE
        SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.payout_id;
    END IF;
    IF p.wallet = 'balance' OR EXISTS (SELECT 1 FROM earning_credit c WHERE c.payout_id = p.id) THEN
        IF NOT earning_credit_fits(p.id) THEN
            RAISE EXCEPTION 'payout %: it is not what the balance got', p.id;
        END IF;
    ELSIF EXISTS (SELECT 1 FROM wallet_send s WHERE s.payout_id = p.id) THEN
        IF NOT wallet_send_fits(p.id) THEN
            RAISE EXCEPTION 'payout %: it is not what left the balance', p.id;
        END IF;
    ELSIF p.amount IS DISTINCT FROM (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = p.id) THEN
        RAISE EXCEPTION 'payout %: its amount is not the sum of its builds', p.id;
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS payout_sum ON earning_credit;
CREATE CONSTRAINT TRIGGER payout_sum AFTER INSERT ON earning_credit
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION payout_sum();

-- As in 0019. What went into a balance is 'paid', as the version before understands it, and the
-- last column tells it from what went to a wallet.
CREATE OR REPLACE VIEW earning_now AS
SELECT e.build_id, e.workspace_id, e.provider_id, e.owner_user_id, e.ordered_by, e.charged, e.share, e.amount,
       e.network, e.closed_at, e.payable_from, p.id AS payout_id, p.paid_at, p.signature,
       CASE WHEN e.reversed_at IS NOT NULL                         THEN 'refunded'
            WHEN e.owner_user_id IS NULL OR e.ordered_by IS NULL   THEN 'unknown'
            WHEN e.owner_user_id = e.ordered_by                    THEN 'own'
            WHEN p.paid_at IS NOT NULL                             THEN 'paid'
            WHEN p.id IS NOT NULL                                  THEN 'in_payout'
            WHEN a.frozen_at IS NOT NULL OR coalesce(s.stopped, false) THEN 'held'
            WHEN e.payable_from > now()                            THEN 'waiting'
            ELSE 'payable' END AS state,
       e.part, e.minutes, coalesce(p.wallet = 'balance', false) AS credited
  FROM earning e
  JOIN credit_account a ON a.workspace_id = e.workspace_id
  LEFT JOIN owner_payout_item i ON i.build_id = e.build_id AND i.part = e.part AND i.held
  LEFT JOIN owner_payout p ON p.id = i.payout_id
  LEFT JOIN LATERAL (SELECT stopped FROM owner_payout_stop WHERE owner_user_id = e.owner_user_id
                      ORDER BY id DESC LIMIT 1) s ON true;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The version before runs with this one in place. Without it, earnings that are in a balance
-- would look like earnings that nobody got, and would be paid a second time.
DO $$ BEGIN
    RAISE EXCEPTION '0023 is not taken back: the version before runs with it';
END $$;
-- +goose StatementEnd
