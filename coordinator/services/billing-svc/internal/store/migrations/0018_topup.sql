-- +goose Up
-- +goose StatementBegin

-- Credit that a workspace buys through Ping (docs/adr/0004-paying-for-builds.md, section 7).
-- Every amount in GRID is a whole number of 0.000000001 GRID. Only internal/ledger writes here.

-- First the account, then the price: each order of a build locks them in this order too.
LOCK TABLE credit_account IN SHARE ROW EXCLUSIVE MODE;

-- What one GRID costs, in whole US cents. A new price is a new migration, like the one of a
-- minute, and an order keeps the price that it was made at. The column is a BIGINT, which makes
-- 9 of 8.5 without a word. It stays one, for the version before reads it while this one starts.
ALTER TABLE price DROP CONSTRAINT IF EXISTS price_currency_check;
ALTER TABLE price ADD CONSTRAINT price_currency_check CHECK (currency = CASE item WHEN 'grid' THEN 'USD' ELSE 'GRID' END);
-- How many GRID one order may have stands beside the price and is changed like it. It is no
-- limit on what somebody buys, for he may order again. No other row has such a number.
ALTER TABLE price ADD COLUMN most INTEGER;
ALTER TABLE price ADD CONSTRAINT price_most_check CHECK (CASE item WHEN 'grid' THEN most IS NOT NULL AND most >= 10 ELSE most IS NULL END);
INSERT INTO price (item, currency, amount, most) VALUES ('grid', 'USD', 8, 1000) ON CONFLICT (item) DO NOTHING;

-- A shop of ours at Ping: an address and the wallet that receives. A payment belongs to the
-- one that it was opened at, whatever the settings say later.
CREATE TABLE IF NOT EXISTS ping_shop (
    number       BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    address      TEXT NOT NULL,
    wallet       TEXT NOT NULL,
    -- Until when its list of changed payments has been read, and who reads it right now.
    list_until   TIMESTAMPTZ NOT NULL DEFAULT now(),
    list_claimed TIMESTAMPTZ,
    -- When the next call there may be, and the next order. All replicas share them.
    next_call    TIMESTAMPTZ NOT NULL DEFAULT now(),
    next_order   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (address, wallet)
);

-- What we asked Ping for. The row is there before the call, so a call that got no
-- answer can be repeated word for word.
CREATE TABLE IF NOT EXISTS topup (
    id           UUID PRIMARY KEY, -- makes the order at Ping repeatable
    workspace_id UUID NOT NULL REFERENCES credit_account (workspace_id),
    shop         BIGINT NOT NULL REFERENCES ping_shop (number),
    units        INTEGER NOT NULL CHECK (units > 0),
    unit_amount  BIGINT NOT NULL CHECK (unit_amount > 0), -- what one unit adds to the balance
    currency     TEXT NOT NULL,
    unit_price   BIGINT NOT NULL CHECK (unit_price > 0),  -- what one unit costs, in the smallest unit of the currency
    who          TEXT NOT NULL,
    request      TEXT NOT NULL, -- the body of the call
    created_at   TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    asked_at     TIMESTAMPTZ DEFAULT clock_timestamp(), -- when we last asked Ping to make the payment. Empty: it said no
    -- What Ping answered. Empty until it does.
    payment_id   TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT '',
    pay_at       TEXT NOT NULL DEFAULT '', -- the page where the buyer pays
    expires_at   TIMESTAMPTZ,
    changed_at   TIMESTAMPTZ,
    other_wallet BOOLEAN NOT NULL DEFAULT false, -- the payment names a wallet that is not ours: nobody may pay it
    looked_at    TIMESTAMPTZ, -- when we last asked for it without a message
    read_at      TIMESTAMPTZ, -- when Ping last said something about it
    lost_at      TIMESTAMPTZ, -- since when its own shop does not know it
    again        BOOLEAN NOT NULL DEFAULT false -- the order has to go to Ping once more, for its payment is lost there. Set by hand
);
CREATE INDEX IF NOT EXISTS topup_workspace ON topup (workspace_id, created_at);
CREATE INDEX IF NOT EXISTS topup_payment ON topup (payment_id);
CREATE INDEX IF NOT EXISTS topup_unfinished ON topup (shop, expires_at) WHERE status IN ('open', 'processing') OR again;

-- What arrived, as Ping says it: a receipt, or money that pays for nothing. What is less than
-- the price is no row of its own but part of a line: one for a buyer and a day, however many
-- transfers there were.
CREATE TABLE IF NOT EXISTS ping_money (
    id           TEXT PRIMARY KEY,                          -- Ping's; of a line ours
    number       BIGINT GENERATED ALWAYS AS IDENTITY UNIQUE, -- ours, for the operator's page
    shop         BIGINT NOT NULL REFERENCES ping_shop (number),
    receipt      BOOLEAN NOT NULL,
    payment_id   TEXT NOT NULL,          -- of a line the newest one
    reference    TEXT NOT NULL,          -- workspace and top-up, as we name them at Ping
    topup_id     UUID REFERENCES topup (id),
    buyer        TEXT NOT NULL,          -- the workspace that the reference names, or the payment when it names none
    day          DATE,                   -- of a line, else empty
    transfers    BIGINT NOT NULL DEFAULT 1 CHECK (transfers > 0),
    token        TEXT NOT NULL,
    decimals     INTEGER NOT NULL,
    amount       NUMERIC NOT NULL CHECK (amount >= 0 AND scale(amount) = 0), -- what was paid, in whichever currency
    quantity     INTEGER NOT NULL DEFAULT 0 CHECK (quantity >= 0), -- of a receipt: how many units it pays for
    kind         TEXT NOT NULL DEFAULT '',  -- of a receipt: whether it came as expected, late or a second time
    simulated    BOOLEAN NOT NULL DEFAULT false, -- a test payment: nobody paid
    outside      TEXT NOT NULL,          -- the transaction on the chain. Empty: several
    payer        TEXT NOT NULL DEFAULT '',
    payer_check  TEXT NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL,
    changed_at   TIMESTAMPTZ NOT NULL,   -- of the payment, as Ping says it: an older copy changes nothing
    first_seen   TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    state        TEXT NOT NULL DEFAULT 'operator'
                 CHECK (state IN ('checking', 'operator', 'booked', 'sent_back', 'closed')),
    why          TEXT NOT NULL DEFAULT '', -- why it is no credit by itself
    workspace_id UUID REFERENCES credit_account (workspace_id),
    done_at      TIMESTAMPTZ,
    done_by      TEXT NOT NULL DEFAULT '',
    done_why     TEXT NOT NULL DEFAULT '',
    credit       BIGINT NOT NULL DEFAULT 0, -- what it added to the balance: its units, at what our own order says a unit adds
    taken_back   BIGINT NOT NULL DEFAULT 0, -- how much of the credit was taken back, for Ping gave the money back to the buyer
    given_back   BIGINT NOT NULL DEFAULT 0, -- the credit for what Ping has given back now: less when that has failed
    named        BOOLEAN NOT NULL DEFAULT true, -- whether Ping's newest answer about its payment has it
    CHECK ((state IN ('booked', 'sent_back', 'closed')) = (done_at IS NOT NULL)),
    CHECK ((state = 'booked') = (workspace_id IS NOT NULL)),
    CHECK ((state = 'booked') = (credit > 0)),
    CHECK (state <> 'booked' OR (receipt AND quantity > 0 AND payer_check IN ('clear', 'none') AND day IS NULL)),
    CHECK (taken_back BETWEEN 0 AND credit),
    CHECK (day IS NOT NULL OR (transfers = 1 AND outside <> '')),
    UNIQUE (buyer, token, decimals, day)
);
-- outside is unique for a transaction, and not for the money in it: one transaction can pay
-- several times. So each receipt that Ping names is money of its own, and credit once by its id.
-- The same money can come under another id, but then Ping does not name the first one any more,
-- or calls it wrong money. That goes back once for each transaction, in whichever payment.
CREATE UNIQUE INDEX IF NOT EXISTS ping_money_back ON ping_money (outside) WHERE state = 'sent_back' AND NOT receipt;
CREATE INDEX IF NOT EXISTS ping_money_outside ON ping_money (outside);
CREATE INDEX IF NOT EXISTS ping_money_topup ON ping_money (topup_id);
CREATE INDEX IF NOT EXISTS ping_money_payment ON ping_money (payment_id);
CREATE INDEX IF NOT EXISTS ping_money_waits ON ping_money (number) WHERE done_at IS NULL;

-- How much of the money below the price of a payment stands in lines already, so that a
-- payment that is read again adds only what is new.
CREATE TABLE IF NOT EXISTS ping_small (
    shop       BIGINT NOT NULL REFERENCES ping_shop (number),
    payment_id TEXT NOT NULL,
    token      TEXT NOT NULL,
    decimals   INTEGER NOT NULL,
    transfers  BIGINT NOT NULL,
    amount     NUMERIC NOT NULL,
    line       BIGINT NOT NULL REFERENCES ping_money (number), -- the newest
    PRIMARY KEY (shop, payment_id, token, decimals)
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Fails as long as there is credit that came through Ping: nobody makes the ledger forget where it is from.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM ping_money WHERE state = 'booked') THEN
        RAISE EXCEPTION 'some of the credit came through Ping, so its tables stay';
    END IF;
END $$;
DROP TABLE IF EXISTS ping_small;
DROP TABLE IF EXISTS ping_money;
DROP TABLE IF EXISTS topup;
DROP TABLE IF EXISTS ping_shop;
DELETE FROM price WHERE item = 'grid';
ALTER TABLE price DROP CONSTRAINT IF EXISTS price_most_check;
ALTER TABLE price DROP COLUMN IF EXISTS most;
ALTER TABLE price DROP CONSTRAINT IF EXISTS price_currency_check;
ALTER TABLE price ADD CONSTRAINT price_currency_check CHECK (currency = 'GRID');
-- +goose StatementEnd
