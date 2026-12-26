-- A phone in the browser has a price for its day (docs/adr/0004-paying-for-builds.md, section 5):
-- the first 20 minutes cost what a minute of a build costs, each further minute of that day a low
-- price, and the data that is kept for a phone a price for each day.
--
-- What a hold or an earning costs is price for its minutes, but low_price for so many of them.
-- Without any, which is what the version before this one writes and what each build has, that is
-- the price for all of them, as before.

-- +goose Up
-- +goose StatementBegin

-- As in 0019: the version before books and pays meanwhile, so all tables are taken at once, or
-- given back after a moment and tried again.
DO $$
DECLARE
    was TEXT := current_setting('lock_timeout');
BEGIN
    PERFORM set_config('lock_timeout', '200ms', true);
    FOR i IN 1..150 LOOP
        BEGIN
            LOCK TABLE credit_account, credit_hold, credit_entry, earning IN ACCESS EXCLUSIVE MODE;
            PERFORM set_config('lock_timeout', was, true);
            RETURN;
        EXCEPTION WHEN lock_not_available THEN
            PERFORM pg_sleep(0.1 * random());
        END;
    END LOOP;
    RAISE EXCEPTION '0022 did not get the tables of the ledger for itself: start again';
END $$;

INSERT INTO price (item, currency, amount) VALUES
    ('phone_low_minute', 'GRID', 10000000), -- a further minute of the day of a phone
    ('phone_gb_day', 'GRID', 100000000)     -- a day of each started GB that is kept for a phone
ON CONFLICT (item) DO NOTHING;

CREATE OR REPLACE FUNCTION minutes_cost(price BIGINT, low_price BIGINT, minutes BIGINT, low BIGINT) RETURNS BIGINT
    LANGUAGE sql IMMUTABLE AS $$ SELECT price * (minutes - low) + low_price * low $$;

-- The days of each phone. A day begins with a minute that was charged at the full price, and has
-- at most 20 of them. Written in the transaction that charges them, under the lock of the workspace.
CREATE TABLE IF NOT EXISTS phone_day (
    workspace_id UUID        NOT NULL REFERENCES credit_account (workspace_id),
    phone_id     TEXT        NOT NULL CHECK (phone_id <> ''),
    begins_at    TIMESTAMPTZ NOT NULL,
    minutes      INTEGER     NOT NULL CHECK (minutes BETWEEN 1 AND 20), -- at the full price
    PRIMARY KEY (workspace_id, phone_id, begins_at)
);

ALTER TABLE credit_hold
    ADD COLUMN IF NOT EXISTS phone_id       TEXT    NOT NULL DEFAULT '', -- whose day counts; empty: no such price
    ADD COLUMN IF NOT EXISTS low_price      BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS first_low      INTEGER NOT NULL DEFAULT 0, -- of first_minutes at the low price, and so on
    ADD COLUMN IF NOT EXISTS reserved_low   INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS earned_low     INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS charged_low    INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS priced_minutes INTEGER NOT NULL DEFAULT 0;
-- priced_minutes keeps a version out that changes or closes such a hold and does not know its low
-- price: it would book each minute at the full one. What it writes for others stands.
ALTER TABLE credit_hold DROP CONSTRAINT IF EXISTS credit_hold_low;
ALTER TABLE credit_hold ADD CONSTRAINT credit_hold_low CHECK (
    CASE WHEN low_price = 0
         THEN phone_id = '' AND first_low = 0 AND reserved_low = 0 AND earned_low = 0 AND charged_low = 0
         ELSE phone_id <> '' AND first_minutes IS NOT NULL AND low_price BETWEEN 1 AND price - 1
              AND first_low BETWEEN 0 AND first_minutes AND reserved_low BETWEEN 0 AND reserved_minutes
              AND earned_low BETWEEN 0 AND earned_minutes AND charged_low BETWEEN 0 AND charged_minutes
              AND priced_minutes = reserved_minutes + earned_minutes + charged_minutes + (closed_at IS NOT NULL)::int END);

ALTER TABLE earning
    ADD COLUMN IF NOT EXISTS low_minutes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE earning DROP CONSTRAINT IF EXISTS earning_low;
ALTER TABLE earning ADD CONSTRAINT earning_low CHECK (low_minutes BETWEEN 0 AND minutes);

ALTER TABLE credit_entry DROP CONSTRAINT IF EXISTS credit_entry_kind_check;
ALTER TABLE credit_entry ADD CONSTRAINT credit_entry_kind_check
    CHECK (kind IN ('grant', 'topup', 'takeback', 'reserve', 'close', 'refund', 'freeze', 'unfreeze', 'send', 'send_back', 'storage'));

-- As in 0019, with the low minutes: those of the parts are together those of the hold.
CREATE OR REPLACE FUNCTION earning_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.reversed_at IS NOT NULL OR NOT EXISTS (
            SELECT 1 FROM credit_hold h
             WHERE h.build_id = NEW.build_id AND h.workspace_id = NEW.workspace_id AND h.provider_id = NEW.provider_id
               AND minutes_cost(h.price, h.low_price, NEW.minutes, NEW.low_minutes) = NEW.charged
               AND CASE WHEN NEW.part = 0 THEN h.closed_at = NEW.closed_at
                        ELSE h.closed_at IS NULL AND h.slice = NEW.part AND h.renewed_at = NEW.closed_at END
               AND (SELECT (NEW.minutes + coalesce(sum(o.minutes), 0), NEW.low_minutes + coalesce(sum(o.low_minutes), 0))
                      FROM earning o WHERE o.build_id = NEW.build_id AND o.part <> NEW.part)
                   = CASE WHEN NEW.part = 0 THEN (h.charged_minutes::bigint, h.charged_low::bigint)
                          ELSE (h.earned_minutes::bigint, h.earned_low::bigint) END
               AND NOT EXISTS (SELECT 1 FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = h.build_id)) THEN
            RAISE EXCEPTION 'earning %, part %: not what the ledger charged for this build', NEW.build_id, NEW.part;
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP <> 'UPDATE' THEN
        RAISE EXCEPTION 'earning: rows are never deleted';
    END IF;
    IF (NEW.build_id, NEW.part, NEW.minutes, NEW.low_minutes, NEW.workspace_id, NEW.provider_id, NEW.charged, NEW.share, NEW.network, NEW.closed_at, NEW.payable_from)
       IS DISTINCT FROM
       (OLD.build_id, OLD.part, OLD.minutes, OLD.low_minutes, OLD.workspace_id, OLD.provider_id, OLD.charged, OLD.share, OLD.network, OLD.closed_at, OLD.payable_from)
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

-- As in 0019, for minutes of two prices.
CREATE OR REPLACE FUNCTION earning_refunded() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM earning WHERE build_id = NEW.reference ORDER BY part FOR UPDATE;
    UPDATE earning e SET reversed_at = clock_timestamp()
     WHERE e.build_id = NEW.reference AND e.reversed_at IS NULL
       AND NOT EXISTS (SELECT 1 FROM owner_payout_item i WHERE i.build_id = e.build_id AND i.part = e.part AND i.held);
    IF NEW.available IS DISTINCT FROM (
        SELECT minutes_cost(h.price, h.low_price, h.charged_minutes, h.charged_low)
               - coalesce((SELECT sum(e.charged) FROM earning e WHERE e.build_id = h.build_id AND e.reversed_at IS NULL), 0)
          FROM credit_hold h WHERE h.build_id = NEW.reference) THEN
        RAISE EXCEPTION 'refund of %: not what its owner gives up', NEW.reference;
    END IF;
    RETURN NULL;
END $$;

-- As in 0021, for minutes of two prices.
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
                  AND e.amount = i.amount
                  AND e.charged = minutes_cost(h.price, h.low_price, e.minutes, e.low_minutes), false))
       OR EXISTS (
           SELECT 1 FROM credit_hold h
            WHERE h.build_id IN (SELECT i.build_id FROM owner_payout_item i WHERE i.payout_id = p.id)
              -- Not more minutes than were charged, and of those not fewer at the low price.
              AND (SELECT sum(e.minutes) > greatest(h.charged_minutes, h.earned_minutes)
                       OR sum(e.minutes - e.low_minutes)
                          > greatest(h.charged_minutes - h.charged_low, h.earned_minutes - h.earned_low)
                     FROM earning e WHERE e.build_id = h.build_id)) THEN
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
-- The version before runs with this one in place. Without it, the low minutes that were charged
-- would look like minutes that somebody paid too little for.
DO $$ BEGIN
    RAISE EXCEPTION '0022 is not taken back: the version before runs with it';
END $$;
-- +goose StatementEnd
