-- +goose Up
-- +goose StatementBegin
-- The wallets to which the owners of the Macs are paid (ADR 0009, section 5).

-- A wallet serves one account, for good.
CREATE TABLE payout_wallet_of (
    wallet        text PRIMARY KEY,
    owner_user_id uuid NOT NULL,
    UNIQUE (wallet, owner_user_id)
);

-- The number that an owner has to sign next. It is good once, and for five minutes.
CREATE TABLE payout_wallet_ask (
    owner_user_id uuid PRIMARY KEY,
    wallet        text NOT NULL,
    number        text NOT NULL,
    made_at       timestamptz NOT NULL DEFAULT now()
);

-- Every wallet that an owner ever set, with what proves it. The last one that is not
-- undone counts, and nothing is paid to him before usable_at.
CREATE TABLE payout_wallet (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_user_id uuid NOT NULL,
    wallet        text NOT NULL,
    network       text NOT NULL,
    number        text NOT NULL UNIQUE,
    signature     text NOT NULL,
    set_at        timestamptz NOT NULL DEFAULT now(),
    usable_at     timestamptz NOT NULL,
    CHECK (usable_at >= set_at),
    FOREIGN KEY (wallet, owner_user_id) REFERENCES payout_wallet_of (wallet, owner_user_id)
);
CREATE INDEX payout_wallet_owner ON payout_wallet (owner_user_id, network, id DESC);

-- A wallet that was undone, or followed by another one, while it still waited. So a
-- wallet that never stood its wait does not come back when the one after it is undone.
CREATE TABLE payout_wallet_undone (
    wallet_id bigint PRIMARY KEY REFERENCES payout_wallet (id),
    why       text NOT NULL CHECK (why IN ('undone', 'followed')),
    at        timestamptz NOT NULL DEFAULT now()
);

-- What an owner is told by mail. A row goes when its mail has left: the address is kept
-- nowhere else here.
CREATE TABLE payout_wallet_mail (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    address text NOT NULL,
    subject text NOT NULL,
    text    text NOT NULL,
    made_at timestamptz NOT NULL DEFAULT now(),
    tries   int NOT NULL DEFAULT 0,
    next_at timestamptz NOT NULL DEFAULT now()
);

CREATE OR REPLACE FUNCTION payout_wallet_undone_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (SELECT usable_at <= now() FROM payout_wallet WHERE id = NEW.wallet_id) THEN
        RAISE EXCEPTION 'payout_wallet_undone: wallet % has stood its wait', NEW.wallet_id;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER payout_wallet_undone_guard BEFORE INSERT ON payout_wallet_undone
    FOR EACH ROW EXECUTE FUNCTION payout_wallet_undone_guard();

CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_wallet_of FOR EACH ROW EXECUTE FUNCTION payout_kept();
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_wallet FOR EACH ROW EXECUTE FUNCTION payout_kept();
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_wallet_undone FOR EACH ROW EXECUTE FUNCTION payout_kept();
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_wallet_of FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_wallet FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_wallet_undone FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- The wallet of each owner now, one for each network.
CREATE VIEW payout_wallet_now AS
SELECT DISTINCT ON (w.owner_user_id, w.network) w.*, w.usable_at <= now() AS usable
  FROM payout_wallet w
 WHERE NOT EXISTS (SELECT FROM payout_wallet_undone u WHERE u.wallet_id = w.id)
 ORDER BY w.owner_user_id, w.network, w.id DESC;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP VIEW IF EXISTS payout_wallet_now;
DROP TABLE IF EXISTS payout_wallet_mail;
DROP TABLE IF EXISTS payout_wallet_undone;
DROP TABLE IF EXISTS payout_wallet;
DROP TABLE IF EXISTS payout_wallet_ask;
DROP TABLE IF EXISTS payout_wallet_of;
DROP FUNCTION IF EXISTS payout_wallet_undone_guard();
-- +goose StatementEnd
