-- The owner of a Mac earns while a phone runs on it, not only when it ends
-- (docs/adr/0009-providers-earn.md, section 10). An earning has parts: part n is what the n-th
-- slice of a phone has charged, part 0 what the close has charged, which is all of a build
-- that was never renewed. Each part is payable, paid or refunded for itself.

-- +goose Up
-- +goose StatementBegin

-- The version before this one goes on booking, paying and showing earnings meanwhile, and takes
-- these tables in more than one order. So all of them are taken here first, in the order in
-- which most of it takes them: who books waits at the account and who looks waits at the view,
-- and neither holds anything yet. For the others this gives everything back after a moment and
-- tries again, long before the database calls it a deadlock and stops one of the two.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE credit_account, earning_now, credit_hold, earning, owner_payout, owner_payout_item IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0019 did not get the tables of the ledger for itself: start again';
END $$;

ALTER TABLE credit_hold
    ADD COLUMN IF NOT EXISTS earned_minutes INTEGER NOT NULL DEFAULT 0; -- what its slices have charged in all
ALTER TABLE credit_hold DROP CONSTRAINT IF EXISTS credit_hold_earned;
ALTER TABLE credit_hold ADD CONSTRAINT credit_hold_earned CHECK (
    earned_minutes BETWEEN 0 AND reserved_minutes
    AND (closed_at IS NULL OR charged_minutes >= earned_minutes)
    AND (earned_minutes = 0 OR (slice > 0 AND provider_id IS NOT NULL)));

ALTER TABLE earning
    ADD COLUMN part    INTEGER NOT NULL DEFAULT 0 CHECK (part >= 0),
    ADD COLUMN minutes INTEGER CHECK (minutes > 0);
UPDATE earning e SET minutes = h.charged_minutes FROM credit_hold h WHERE h.build_id = e.build_id;
ALTER TABLE earning ALTER COLUMN minutes SET NOT NULL;

ALTER TABLE owner_payout_item ADD COLUMN part INTEGER NOT NULL DEFAULT 0;
ALTER TABLE owner_payout_item DROP CONSTRAINT owner_payout_item_build_id_fkey;
ALTER TABLE owner_payout_item DROP CONSTRAINT owner_payout_item_pkey;
ALTER TABLE earning DROP CONSTRAINT earning_pkey;
ALTER TABLE earning ADD PRIMARY KEY (build_id, part);
ALTER TABLE owner_payout_item ADD PRIMARY KEY (payout_id, build_id, part);
ALTER TABLE owner_payout_item ADD CONSTRAINT owner_payout_item_earning_fkey
    FOREIGN KEY (build_id, part) REFERENCES earning (build_id, part);
DROP INDEX payout_item_once;
CREATE UNIQUE INDEX payout_item_once ON owner_payout_item (build_id, part) WHERE held;

-- As in 0013, for one part: the parts of a build are together what its hold says that was
-- charged. A trigger runs also for a row that ON CONFLICT then leaves out, so the part itself
-- is not counted among the others.
CREATE OR REPLACE FUNCTION earning_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.reversed_at IS NOT NULL OR NOT EXISTS (
            SELECT 1 FROM credit_hold h
             WHERE h.build_id = NEW.build_id AND h.workspace_id = NEW.workspace_id AND h.provider_id = NEW.provider_id
               AND h.price * NEW.minutes = NEW.charged
               AND CASE WHEN NEW.part = 0 THEN h.closed_at = NEW.closed_at
                        ELSE h.closed_at IS NULL AND h.slice = NEW.part AND h.renewed_at = NEW.closed_at END
               AND NEW.minutes + coalesce((SELECT sum(o.minutes) FROM earning o
                                            WHERE o.build_id = NEW.build_id AND o.part <> NEW.part), 0)
                   = CASE WHEN NEW.part = 0 THEN h.charged_minutes ELSE h.earned_minutes END
               AND NOT EXISTS (SELECT 1 FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = h.build_id)) THEN
            RAISE EXCEPTION 'earning %, part %: not what the ledger charged for this build', NEW.build_id, NEW.part;
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP <> 'UPDATE' THEN
        RAISE EXCEPTION 'earning: rows are never deleted';
    END IF;
    IF (NEW.build_id, NEW.part, NEW.minutes, NEW.workspace_id, NEW.provider_id, NEW.charged, NEW.share, NEW.network, NEW.closed_at, NEW.payable_from)
       IS DISTINCT FROM
       (OLD.build_id, OLD.part, OLD.minutes, OLD.workspace_id, OLD.provider_id, OLD.charged, OLD.share, OLD.network, OLD.closed_at, OLD.payable_from)
       OR (OLD.owner_user_id IS NOT NULL AND NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id)
       OR (OLD.ordered_by IS NOT NULL AND NEW.ordered_by IS DISTINCT FROM OLD.ordered_by)
       OR (OLD.reversed_at IS NOT NULL AND NEW.reversed_at IS DISTINCT FROM OLD.reversed_at) THEN
        RAISE EXCEPTION 'earning %, part %: what is written stays', OLD.build_id, OLD.part;
    END IF;
    IF NEW.reversed_at IS NOT NULL AND EXISTS (
        SELECT 1 FROM owner_payout_item i WHERE i.build_id = OLD.build_id AND i.part = OLD.part AND i.held) THEN
        RAISE EXCEPTION 'earning %, part %: it is in a payout', OLD.build_id, OLD.part;
    END IF;
    RETURN NEW;
END $$;

-- A refund gives the customer back exactly the parts that are in no payout, and the owner does
-- not earn those. The first statement waits for a payout that is just taking one of them; only
-- the next one sees what it took.
CREATE OR REPLACE FUNCTION earning_refunded() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM earning WHERE build_id = NEW.reference ORDER BY part FOR UPDATE;
    UPDATE earning e SET reversed_at = clock_timestamp()
     WHERE e.build_id = NEW.reference AND e.reversed_at IS NULL
       AND NOT EXISTS (SELECT 1 FROM owner_payout_item i WHERE i.build_id = e.build_id AND i.part = e.part AND i.held);
    IF NEW.available IS DISTINCT FROM (
        SELECT h.price * h.charged_minutes - coalesce((SELECT sum(e.charged) FROM earning e
                                                        WHERE e.build_id = h.build_id AND e.reversed_at IS NULL), 0)
          FROM credit_hold h WHERE h.build_id = NEW.reference) THEN
        RAISE EXCEPTION 'refund of %: not what its owner gives up', NEW.reference;
    END IF;
    RETURN NULL;
END $$;

-- As in 0013, for one part.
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
    IF NOT NEW.held OR p.paid_at IS NOT NULL OR p.returned_at IS NOT NULL
       OR e.owner_user_id IS DISTINCT FROM p.owner_user_id OR e.amount <> NEW.amount OR e.network <> p.network
       OR NOT EXISTS (SELECT 1 FROM earning_now n
                       WHERE n.build_id = NEW.build_id AND n.part = NEW.part AND n.state = 'payable') THEN
        RAISE EXCEPTION 'payout %: build %, part % is not payable to this owner', NEW.payout_id, NEW.build_id, NEW.part;
    END IF;
    RETURN NEW;
END $$;

-- As in 0015, for one part, and the parts of a build are together never more than was charged.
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

-- The states are those of 0013, each for one part.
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
       e.part, e.minutes
  FROM earning e
  JOIN credit_account a ON a.workspace_id = e.workspace_id
  LEFT JOIN owner_payout_item i ON i.build_id = e.build_id AND i.part = e.part AND i.held
  LEFT JOIN owner_payout p ON p.id = i.payout_id
  LEFT JOIN LATERAL (SELECT stopped FROM owner_payout_stop WHERE owner_user_id = e.owner_user_id
                      ORDER BY id DESC LIMIT 1) s ON true;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The way back is the backup: 0016 cannot say what a slice has earned, and a build of which a
-- part was paid would look unpaid.
DO $$ BEGIN
    RAISE EXCEPTION '0019 is not taken back: go back to the backup from before it';
END $$;
-- +goose StatementEnd
