-- A person connects his Ping wallet, and can disconnect a wallet (docs/adr/0009-providers-earn.md,
-- section 5.1). The wallet goes into payout_wallet like any other, with the same wait.

-- +goose Up
-- +goose StatementBegin

-- Before the tables behind it, as everybody who reads it or sets a wallet takes them.
LOCK TABLE payout_wallet_now IN ACCESS EXCLUSIVE MODE;

-- The last ask of a person, and the wallet that has answered it. It is no wallet of his before
-- he says yes on the page that made the ask. The rows go after an hour.
CREATE TABLE IF NOT EXISTS wallet_connect (
    owner_user_id uuid        PRIMARY KEY,
    id            uuid        NOT NULL UNIQUE, -- the browser that made the ask has it. It never stands in the link
    ask           text        NOT NULL UNIQUE CHECK (ask ~ '^[A-Za-z0-9]{32}$'),
    made_at       timestamptz NOT NULL DEFAULT now(),
    wallet        text,
    message       text,
    signature     text,
    proven_at     timestamptz,
    connected_at  timestamptz,
    CHECK (num_nulls(wallet, message, signature, proven_at) IN (0, 4)),
    CHECK (connected_at IS NULL OR proven_at IS NOT NULL)
);

-- What a wallet of payout_wallet has signed, word for word, when it was connected with Ping. The
-- text of the others can be made again from their row.
CREATE TABLE IF NOT EXISTS payout_wallet_message (
    wallet_id bigint PRIMARY KEY REFERENCES payout_wallet (id),
    message   text   NOT NULL CHECK (message <> '')
);

-- A wallet that its owner has disconnected. No other one comes back for it.
CREATE TABLE IF NOT EXISTS payout_wallet_ended (
    wallet_id bigint PRIMARY KEY REFERENCES payout_wallet (id),
    at        timestamptz NOT NULL DEFAULT now()
);

DROP TRIGGER IF EXISTS payout_kept ON payout_wallet_message;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_wallet_message FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON payout_wallet_message;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_wallet_message FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_kept ON payout_wallet_ended;
CREATE TRIGGER payout_kept BEFORE UPDATE OR DELETE ON payout_wallet_ended FOR EACH ROW EXECUTE FUNCTION payout_kept();
DROP TRIGGER IF EXISTS payout_no_truncate ON payout_wallet_ended;
CREATE TRIGGER payout_no_truncate BEFORE TRUNCATE ON payout_wallet_ended FOR EACH STATEMENT EXECUTE FUNCTION payout_kept();

-- As in 0014, for the version before too: the last wallet that was not undone, and none when that
-- one was disconnected. New is the message at the end.
CREATE OR REPLACE VIEW payout_wallet_now AS
SELECT w.id, w.owner_user_id, w.wallet, w.network, w.number, w.signature, w.set_at, w.usable_at,
       w.usable_at <= now() AS usable, coalesce(m.message, '') AS message
  FROM (SELECT DISTINCT ON (p.owner_user_id, p.network) p.*
          FROM payout_wallet p
         WHERE NOT EXISTS (SELECT FROM payout_wallet_undone u WHERE u.wallet_id = p.id)
         ORDER BY p.owner_user_id, p.network, p.id DESC) w
  LEFT JOIN payout_wallet_message m ON m.wallet_id = w.id
 WHERE NOT EXISTS (SELECT FROM payout_wallet_ended e WHERE e.wallet_id = w.id);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The version before knows neither the text that such a wallet has signed nor that one was
-- disconnected, and would pay to it. So this goes back only while there is none.
DO $$ BEGIN
    IF EXISTS (SELECT FROM payout_wallet_message) OR EXISTS (SELECT FROM payout_wallet_ended) THEN
        RAISE EXCEPTION '0020 is not taken back: somebody has connected a Ping wallet, or disconnected a wallet';
    END IF;
END $$;
DROP VIEW payout_wallet_now;
CREATE VIEW payout_wallet_now AS
SELECT DISTINCT ON (w.owner_user_id, w.network) w.*, w.usable_at <= now() AS usable
  FROM payout_wallet w
 WHERE NOT EXISTS (SELECT FROM payout_wallet_undone u WHERE u.wallet_id = w.id)
 ORDER BY w.owner_user_id, w.network, w.id DESC;
DROP TABLE IF EXISTS payout_wallet_ended;
DROP TABLE IF EXISTS payout_wallet_message;
DROP TABLE IF EXISTS wallet_connect;
-- +goose StatementEnd
