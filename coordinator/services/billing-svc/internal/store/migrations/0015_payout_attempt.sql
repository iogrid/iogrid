-- +goose Up
-- +goose StatementBegin

-- What payout-svc writes down before it sends a payout (docs/adr/0009-providers-earn.md,
-- sections 7 to 9). It signs in as payout_user, which may do what GrantPayouts of
-- internal/store says and nothing else; so the checks here are made by functions that run
-- with the rights of their owner.

-- A transaction that pays a payout, signed and kept here before it is sent for the first
-- time. After a loss the same bytes are sent again, and the chain takes them once.
CREATE TABLE IF NOT EXISTS payout_attempt (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    payout_id    UUID        NOT NULL REFERENCES owner_payout (id),
    sender       TEXT        NOT NULL CHECK (sender <> ''),  -- the wallet that signs
    wallet       TEXT        NOT NULL CHECK (wallet <> ''),  -- the wallet of the owner
    account      TEXT        NOT NULL CHECK (account <> ''), -- the token account of that wallet
    amount       BIGINT      NOT NULL CHECK (amount > 0),
    opens        BOOLEAN     NOT NULL,                       -- it opens the account and pays its rent
    lamports     BIGINT      NOT NULL CHECK (lamports > 0),  -- the most it costs in SOL: fee and rent
    genesis      TEXT        NOT NULL CHECK (genesis <> ''), -- the chain it is good for
    signature    TEXT        NOT NULL UNIQUE CHECK (signature <> ''),
    raw          BYTEA       NOT NULL CHECK (length(raw) > 0),
    first_slot   BIGINT      NOT NULL CHECK (first_slot > 0),   -- the last final block before it was signed
    first_height BIGINT      NOT NULL CHECK (first_height > 0),
    last_height  BIGINT      NOT NULL CHECK (last_height > first_height), -- it is void in every later block
    day          DATE        NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')::date,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at      TIMESTAMPTZ,
    missed_at    TIMESTAMPTZ, -- the first of the two looks that find it void
    ended_at     TIMESTAMPTZ,
    outcome      TEXT        NOT NULL DEFAULT '' CHECK (outcome IN ('', 'paid', 'failed', 'lost')),
    why          TEXT        NOT NULL DEFAULT '',
    CHECK ((outcome = '') = (ended_at IS NULL))
);
-- Never two transactions that could both pay the same payout.
CREATE UNIQUE INDEX IF NOT EXISTS payout_attempt_once ON payout_attempt (payout_id) WHERE outcome IN ('', 'paid');
-- The rent of an account is paid once for a wallet, also when its owner closes the account.
CREATE UNIQUE INDEX IF NOT EXISTS payout_attempt_rent ON payout_attempt (wallet) WHERE opens AND outcome IN ('', 'paid');
CREATE INDEX IF NOT EXISTS payout_attempt_day ON payout_attempt (day);

-- The transactions of the paying wallet that no attempt names and that are explained: what
-- came in, and what an operator has looked at himself, as after a restore of the database.
CREATE TABLE IF NOT EXISTS payout_known (
    signature  TEXT        PRIMARY KEY CHECK (signature <> ''),
    what       TEXT        NOT NULL DEFAULT 'came in' CHECK (what IN ('came in', 'paid', 'other')),
    who        TEXT        NOT NULL DEFAULT 'payout-svc' CHECK (who <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Up to where payout-svc has read the history of the paying wallet and found every transaction
-- explained. The next look begins there. An operator enters the first one by hand where the
-- node of the chain does not reach back to the first earning.
CREATE TABLE IF NOT EXISTS payout_look (
    id   BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    slot BIGINT      NOT NULL CHECK (slot > 0),
    at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    who  TEXT        NOT NULL DEFAULT 'payout-svc' CHECK (who <> '')
);

-- An attempt is written only for an open payout, and only when all that was approved still
-- holds: the sum, each build, the wallet, and that nobody has stopped the payouts of this owner.
-- payout-svc has checked the same with its own code before.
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
    IF p.amount IS DISTINCT FROM (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = p.id AND i.held)
       OR EXISTS (
           SELECT 1 FROM owner_payout_item i
             LEFT JOIN earning e ON e.build_id = i.build_id
             LEFT JOIN credit_hold h ON h.build_id = i.build_id
            WHERE i.payout_id = p.id
              -- 85 is the share of ADR 0009. A larger one needs a migration, on purpose.
              AND NOT coalesce(i.held AND e.owner_user_id = p.owner_user_id AND e.ordered_by <> e.owner_user_id
                  AND e.reversed_at IS NULL AND e.payable_from <= now() AND e.network = p.network AND e.share <= 85
                  AND e.amount = i.amount AND e.charged = h.price * h.charged_minutes, false)) THEN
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
DROP TRIGGER IF EXISTS payout_attempt_new ON payout_attempt;
CREATE TRIGGER payout_attempt_new BEFORE INSERT ON payout_attempt FOR EACH ROW EXECUTE FUNCTION payout_attempt_new();

-- What was signed stays, and an attempt ends once.
CREATE OR REPLACE FUNCTION payout_attempt_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.id, NEW.payout_id, NEW.sender, NEW.wallet, NEW.account, NEW.amount, NEW.opens, NEW.lamports, NEW.genesis,
        NEW.signature, NEW.raw, NEW.first_slot, NEW.first_height, NEW.last_height, NEW.day, NEW.created_at)
       IS DISTINCT FROM
       (OLD.id, OLD.payout_id, OLD.sender, OLD.wallet, OLD.account, OLD.amount, OLD.opens, OLD.lamports, OLD.genesis,
        OLD.signature, OLD.raw, OLD.first_slot, OLD.first_height, OLD.last_height, OLD.day, OLD.created_at)
       OR OLD.outcome <> '' THEN
        RAISE EXCEPTION 'payout attempt %: what was signed stays, and it ends once', OLD.id;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS payout_attempt_guard ON payout_attempt;
CREATE TRIGGER payout_attempt_guard BEFORE UPDATE ON payout_attempt FOR EACH ROW EXECUTE FUNCTION payout_attempt_guard();

-- The payout is paid in the same transaction as its attempt.
CREATE OR REPLACE FUNCTION payout_attempt_paid() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path FROM CURRENT AS $$
BEGIN
    UPDATE owner_payout SET paid_at = NEW.ended_at, signature = NEW.signature WHERE id = NEW.payout_id;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS payout_attempt_paid ON payout_attempt;
CREATE TRIGGER payout_attempt_paid AFTER UPDATE ON payout_attempt
    FOR EACH ROW WHEN (NEW.outcome = 'paid') EXECUTE FUNCTION payout_attempt_paid();

-- A payout comes back only when nothing that was signed for it can still pay it, whoever asks.
CREATE OR REPLACE FUNCTION payout_return_guard() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path FROM CURRENT AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM payout_attempt a WHERE a.payout_id = NEW.id AND a.outcome IN ('', 'paid')) THEN
        RAISE EXCEPTION 'payout %: a transaction for it may still count', NEW.id;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS payout_return_guard ON owner_payout;
CREATE TRIGGER payout_return_guard BEFORE UPDATE ON owner_payout
    FOR EACH ROW WHEN (NEW.returned_at IS NOT NULL) EXECUTE FUNCTION payout_return_guard();

-- The one way of payout-svc to give a payout back. The reason stands on the page of its owner.
CREATE OR REPLACE FUNCTION payout_return(payout UUID, reason TEXT) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path FROM CURRENT AS $$
    UPDATE owner_payout SET returned_at = now(), return_reason = reason WHERE id = payout;
$$;
REVOKE ALL ON FUNCTION payout_return(UUID, TEXT) FROM PUBLIC;

-- For an operator, after a restore of the database: this transaction of the paying wallet is
-- known, and it has paid this payout, or no payout (NULL) when it was something else.
CREATE OR REPLACE FUNCTION payout_seen(tx TEXT, payout UUID, operator TEXT) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO payout_known (signature, what, who) VALUES (tx, CASE WHEN payout IS NULL THEN 'other' ELSE 'paid' END, operator);
    IF payout IS NOT NULL THEN
        UPDATE owner_payout SET paid_at = now(), signature = tx WHERE id = payout;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'payout %: there is none', payout;
        END IF;
        IF EXISTS (SELECT 1 FROM payout_attempt a WHERE a.payout_id = payout AND a.outcome IN ('', 'paid')) THEN
            RAISE EXCEPTION 'payout %: payout-svc has a transaction of its own for it', payout;
        END IF;
    END IF;
END $$;
REVOKE ALL ON FUNCTION payout_seen(TEXT, UUID, TEXT) FROM PUBLIC;

DROP TRIGGER IF EXISTS payout_kept ON payout_attempt;
CREATE TRIGGER payout_kept BEFORE DELETE ON payout_attempt FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_kept ON payout_known;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_known FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON payout_attempt;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_attempt FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON payout_known;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_known FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_kept ON payout_look;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_look FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON payout_look;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_look FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS payout_return_guard ON owner_payout;
DROP TABLE IF EXISTS payout_look;
DROP TABLE IF EXISTS payout_known;
DROP TABLE IF EXISTS payout_attempt;
DROP FUNCTION IF EXISTS payout_seen(TEXT, UUID, TEXT);
DROP FUNCTION IF EXISTS payout_return(UUID, TEXT);
DROP FUNCTION IF EXISTS payout_return_guard();
DROP FUNCTION IF EXISTS payout_attempt_paid();
DROP FUNCTION IF EXISTS payout_attempt_guard();
DROP FUNCTION IF EXISTS payout_attempt_new();
-- +goose StatementEnd
