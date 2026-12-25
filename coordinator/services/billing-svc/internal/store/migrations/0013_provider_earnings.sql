-- What the owner of a Mac earns, and what he was paid (ADR 0009). All amounts are whole
-- numbers of 0.000000001 GRID, as in 0011.

-- +goose Up
-- +goose StatementBegin

-- The version before still books while this runs. All three at once, before anything else:
-- taken one by one they come in another order than a booking takes them, and both stop.
LOCK TABLE credit_account, credit_hold, credit_entry IN SHARE ROW EXCLUSIVE MODE;

-- One row for one charged build, written by the close of its hold. Its amount is counted
-- by the database from the charge and the share, and is 0 for a build on one's own Mac.
CREATE TABLE earning (
    build_id      TEXT PRIMARY KEY REFERENCES credit_hold,
    workspace_id  UUID NOT NULL REFERENCES credit_account, -- the customer
    provider_id   UUID NOT NULL, -- the Mac
    owner_user_id UUID,          -- who owned the Mac when the build ended
    ordered_by    UUID,          -- who ordered the build
    charged       BIGINT NOT NULL CHECK (charged > 0),
    share         INTEGER NOT NULL CHECK (share BETWEEN 1 AND 100), -- percent of the charge
    amount        BIGINT NOT NULL GENERATED ALWAYS AS
                      (CASE WHEN owner_user_id = ordered_by THEN 0 ELSE charged * share / 100 END) STORED,
    network       TEXT NOT NULL CHECK (network = 'devnet'), -- where the charge has its worth
    closed_at     TIMESTAMPTZ NOT NULL,
    payable_from  TIMESTAMPTZ NOT NULL CHECK (payable_from >= closed_at),
    reversed_at   TIMESTAMPTZ -- the build was refunded
);
CREATE INDEX earning_owner ON earning (owner_user_id, closed_at DESC, build_id);
CREATE INDEX earning_provider ON earning (provider_id);

-- Who stopped or released the payouts of an owner, and why. The newest row counts.
CREATE TABLE owner_payout_stop (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_user_id UUID NOT NULL,
    stopped       BOOLEAN NOT NULL,
    who           TEXT NOT NULL CHECK (who <> ''),
    why           TEXT NOT NULL CHECK (why <> ''),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX payout_stop_owner ON owner_payout_stop (owner_user_id, id DESC);

-- One approved payout. An owner has at most one that is open. It ends paid, with the transfer
-- that is final on the chain, or returned, and then its builds are payable again.
-- What keeps a build from being paid twice is payout_item_once below and the signed attempt of
-- payout-svc, not the rhythm: how often an owner is paid is a setting (IOGRID_PAYOUT_EVERY).
CREATE TABLE owner_payout (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id UUID NOT NULL,
    day           DATE NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')::date, -- the limits of a day count by it
    wallet        TEXT NOT NULL CHECK (wallet <> ''),
    amount        BIGINT NOT NULL CHECK (amount > 0),
    network       TEXT NOT NULL CHECK (network = 'devnet'),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    paid_at       TIMESTAMPTZ,
    signature     TEXT UNIQUE,
    returned_at   TIMESTAMPTZ,
    return_reason TEXT NOT NULL DEFAULT '',
    CHECK (paid_at IS NULL OR returned_at IS NULL),
    CHECK ((paid_at IS NULL) = (signature IS NULL)),
    CHECK ((returned_at IS NULL) = (return_reason = ''))
);
CREATE INDEX payout_open ON owner_payout (created_at) WHERE paid_at IS NULL AND returned_at IS NULL;
CREATE UNIQUE INDEX payout_one_open ON owner_payout (owner_user_id) WHERE paid_at IS NULL AND returned_at IS NULL;
CREATE INDEX payout_owner ON owner_payout (owner_user_id, created_at DESC);
CREATE INDEX payout_day ON owner_payout (day);

-- The builds of a payout. A build is in one payout that was not returned, never in two.
CREATE TABLE owner_payout_item (
    payout_id UUID NOT NULL REFERENCES owner_payout,
    build_id  TEXT NOT NULL REFERENCES earning,
    amount    BIGINT NOT NULL CHECK (amount > 0),
    held      BOOLEAN NOT NULL DEFAULT true, -- false once the payout was returned
    PRIMARY KEY (payout_id, build_id)
);
CREATE UNIQUE INDEX payout_item_once ON owner_payout_item (build_id) WHERE held;

-- An earning says what its hold says, and changes only in two ways: an owner or an orderer
-- that was not known is filled in once, and a refund reverses it, but not when it was paid out.
CREATE OR REPLACE FUNCTION earning_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.reversed_at IS NOT NULL OR NOT EXISTS (
            SELECT 1 FROM credit_hold h
             WHERE h.build_id = NEW.build_id AND h.workspace_id = NEW.workspace_id AND h.provider_id = NEW.provider_id
               AND h.closed_at = NEW.closed_at AND h.price * h.charged_minutes = NEW.charged
               AND NOT EXISTS (SELECT 1 FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = h.build_id)) THEN
            RAISE EXCEPTION 'earning %: not what the ledger charged for this build', NEW.build_id;
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP <> 'UPDATE' THEN
        RAISE EXCEPTION 'earning: rows are never deleted';
    END IF;
    IF (NEW.build_id, NEW.workspace_id, NEW.provider_id, NEW.charged, NEW.share, NEW.network, NEW.closed_at, NEW.payable_from)
       IS DISTINCT FROM
       (OLD.build_id, OLD.workspace_id, OLD.provider_id, OLD.charged, OLD.share, OLD.network, OLD.closed_at, OLD.payable_from)
       OR (OLD.owner_user_id IS NOT NULL AND NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id)
       OR (OLD.ordered_by IS NOT NULL AND NEW.ordered_by IS DISTINCT FROM OLD.ordered_by)
       OR (OLD.reversed_at IS NOT NULL AND NEW.reversed_at IS DISTINCT FROM OLD.reversed_at) THEN
        RAISE EXCEPTION 'earning %: what is written stays', OLD.build_id;
    END IF;
    IF NEW.reversed_at IS NOT NULL AND EXISTS (SELECT 1 FROM owner_payout_item i WHERE i.build_id = OLD.build_id AND i.held) THEN
        RAISE EXCEPTION 'earning %: it is in a payout', OLD.build_id;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS earning_guard ON earning;
CREATE TRIGGER earning_guard BEFORE INSERT OR UPDATE OR DELETE ON earning
    FOR EACH ROW EXECUTE FUNCTION earning_guard();

-- What the customer gets back the owner does not earn. The database does this itself: while
-- billing-svc is rolled out, the version before it still refunds and knows no earnings.
CREATE OR REPLACE FUNCTION earning_refunded() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE earning SET reversed_at = clock_timestamp() WHERE build_id = NEW.reference AND reversed_at IS NULL;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS earning_refunded ON credit_entry;
CREATE TRIGGER earning_refunded AFTER INSERT ON credit_entry
    FOR EACH ROW WHEN (NEW.kind = 'refund') EXECUTE FUNCTION earning_refunded();

-- What was approved stays. A payout ends once, and gives its builds back when it is returned.
CREATE OR REPLACE FUNCTION payout_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.id, NEW.owner_user_id, NEW.day, NEW.wallet, NEW.amount, NEW.network, NEW.created_at)
       IS DISTINCT FROM (OLD.id, OLD.owner_user_id, OLD.day, OLD.wallet, OLD.amount, OLD.network, OLD.created_at) THEN
        RAISE EXCEPTION 'payout %: what was approved stays', OLD.id;
    END IF;
    IF OLD.paid_at IS NOT NULL OR OLD.returned_at IS NOT NULL THEN
        RAISE EXCEPTION 'payout %: it has ended', OLD.id;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS payout_guard ON owner_payout;
CREATE TRIGGER payout_guard BEFORE UPDATE ON owner_payout FOR EACH ROW EXECUTE FUNCTION payout_guard();

CREATE OR REPLACE FUNCTION payout_give_back() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE owner_payout_item SET held = false WHERE payout_id = NEW.id;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS payout_give_back ON owner_payout;
CREATE TRIGGER payout_give_back AFTER UPDATE ON owner_payout
    FOR EACH ROW WHEN (NEW.returned_at IS NOT NULL) EXECUTE FUNCTION payout_give_back();

-- A payout takes only builds of its owner that are payable, each with its whole amount. The
-- lock on the earning makes a refund of the same build wait, and it then sees the payout.
CREATE OR REPLACE FUNCTION payout_item_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    p owner_payout;
    e earning;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        SELECT * INTO STRICT p FROM owner_payout WHERE id = OLD.payout_id;
        IF NOT OLD.held OR NEW.held OR p.returned_at IS NULL
           OR (NEW.payout_id, NEW.build_id, NEW.amount) IS DISTINCT FROM (OLD.payout_id, OLD.build_id, OLD.amount) THEN
            RAISE EXCEPTION 'payout %: its builds stay as they are', OLD.payout_id;
        END IF;
        RETURN NEW;
    END IF;
    SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.payout_id FOR UPDATE;
    SELECT * INTO STRICT e FROM earning WHERE build_id = NEW.build_id FOR UPDATE;
    IF NOT NEW.held OR p.paid_at IS NOT NULL OR p.returned_at IS NOT NULL
       OR e.owner_user_id IS DISTINCT FROM p.owner_user_id OR e.amount <> NEW.amount OR e.network <> p.network
       OR NOT EXISTS (SELECT 1 FROM earning_now n WHERE n.build_id = NEW.build_id AND n.state = 'payable') THEN
        RAISE EXCEPTION 'payout %: build % is not payable to this owner', NEW.payout_id, NEW.build_id;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS payout_item_guard ON owner_payout_item;
CREATE TRIGGER payout_item_guard BEFORE INSERT OR UPDATE ON owner_payout_item
    FOR EACH ROW EXECUTE FUNCTION payout_item_guard();

-- At the end of the transaction the amount of a payout is the sum of its builds.
CREATE OR REPLACE FUNCTION payout_sum() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    p owner_payout;
BEGIN
    IF TG_TABLE_NAME = 'owner_payout' THEN
        SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.id;
    ELSE
        SELECT * INTO STRICT p FROM owner_payout WHERE id = NEW.payout_id;
    END IF;
    IF p.amount IS DISTINCT FROM (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = p.id) THEN
        RAISE EXCEPTION 'payout %: its amount is not the sum of its builds', p.id;
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS payout_sum ON owner_payout;
CREATE CONSTRAINT TRIGGER payout_sum AFTER INSERT ON owner_payout
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION payout_sum();
DROP TRIGGER IF EXISTS payout_sum ON owner_payout_item;
CREATE CONSTRAINT TRIGGER payout_sum AFTER INSERT ON owner_payout_item
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION payout_sum();

CREATE OR REPLACE FUNCTION payout_kept() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '%: rows are never changed or deleted', TG_TABLE_NAME;
END $$;
DROP TRIGGER IF EXISTS payout_kept ON owner_payout;
CREATE TRIGGER payout_kept BEFORE DELETE ON owner_payout FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_kept ON owner_payout_item;
CREATE TRIGGER payout_kept BEFORE DELETE ON owner_payout_item FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_kept ON owner_payout_stop;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON owner_payout_stop FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON earning;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON earning FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON owner_payout;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON owner_payout FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON owner_payout_item;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON owner_payout_item FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON owner_payout_stop;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON owner_payout_stop FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- In which of its states an earning is now. Every sum, list and payout asks here:
--   refunded   the build was given back to the customer: nothing is earned
--   unknown    nobody told us who owned the Mac or who ordered the build: never paid
--   own        ordered by the owner of the Mac: nothing is earned
--   paid       final on the chain
--   in_payout  approved, on its way
--   held       an operator stopped the owner or froze the customer
--   waiting    until payable_from
--   payable    goes into the next payout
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
            ELSE 'payable' END AS state
  FROM earning e
  JOIN credit_account a ON a.workspace_id = e.workspace_id
  LEFT JOIN owner_payout_item i ON i.build_id = e.build_id AND i.held
  LEFT JOIN owner_payout p ON p.id = i.payout_id
  LEFT JOIN LATERAL (SELECT stopped FROM owner_payout_stop WHERE owner_user_id = e.owner_user_id
                      ORDER BY id DESC LIMIT 1) s ON true;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP VIEW IF EXISTS earning_now;
DROP TABLE IF EXISTS owner_payout_item;
DROP TABLE IF EXISTS owner_payout;
DROP TABLE IF EXISTS owner_payout_stop;
DROP TABLE IF EXISTS earning;
DROP TRIGGER IF EXISTS earning_refunded ON credit_entry;
DROP FUNCTION IF EXISTS earning_refunded();
DROP FUNCTION IF EXISTS payout_kept();
DROP FUNCTION IF EXISTS payout_sum();
DROP FUNCTION IF EXISTS payout_item_guard();
DROP FUNCTION IF EXISTS payout_give_back();
DROP FUNCTION IF EXISTS payout_guard();
DROP FUNCTION IF EXISTS earning_guard();
-- +goose StatementEnd
