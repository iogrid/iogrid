package ledger

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Shop is a shop of ours at Ping. Another address or another wallet is another shop: a
// payment is asked for at the one that it was opened at, whatever the settings say later.
type Shop struct {
	Number          int64
	Address, Wallet string
}

// ShopAt returns the shop at an address with a wallet. A new one is remembered, and its list
// of changed payments is read from now on.
func (l *Ledger) ShopAt(ctx context.Context, address, wallet string) (Shop, error) {
	s := Shop{Address: address, Wallet: wallet}
	err := l.pool.QueryRow(ctx, `SELECT number FROM ping_shop WHERE address = $1 AND wallet = $2`, address, wallet).Scan(&s.Number)
	if errors.Is(err, pgx.ErrNoRows) {
		err = l.pool.QueryRow(ctx, `
			INSERT INTO ping_shop (address, wallet) VALUES ($1, $2)
			ON CONFLICT (address, wallet) DO UPDATE SET address = excluded.address RETURNING number`, address, wallet).Scan(&s.Number)
	}
	return s, err
}

// Shops returns every shop that we ever had, the newest first.
func (l *Ledger) Shops(ctx context.Context) ([]Shop, error) {
	rows, err := l.pool.Query(ctx, `SELECT number, address, wallet FROM ping_shop ORDER BY number DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Shop])
}

// Turn reserves the moment of the next call to a shop, for all replicas together: two calls lie
// this far apart. It returns how long that is from now. No is that it would be longer than
// most, or that the shop has told us to wait, and then nothing is reserved.
func (l *Ledger) Turn(ctx context.Context, shop int64, order bool, apart, most time.Duration) (wait time.Duration, ok bool, err error) {
	var secs float64
	err = l.pool.QueryRow(ctx, `
		UPDATE ping_shop SET next_call = greatest(next_call, clock_timestamp()) + make_interval(secs => $3)
		 WHERE number = $1 AND next_call <= clock_timestamp() + make_interval(secs => $4) AND NOT ($2 AND next_order > clock_timestamp())
		RETURNING extract(epoch FROM next_call - clock_timestamp())::float8 - $3::float8`,
		shop, order, apart.Seconds(), most.Seconds()).Scan(&secs)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return max(time.Duration(secs*float64(time.Second)), 0), err == nil, err
}

// Rest keeps every replica from calling a shop for a while, for it said that there were too
// many calls. When it said that to an order, only orders wait: it may have too many open
// payments for one more, and can still tell us about those.
func (l *Ledger) Rest(ctx context.Context, shop int64, order bool, wait time.Duration) error {
	_, err := l.pool.Exec(ctx, `
		UPDATE ping_shop SET next_call  = CASE WHEN $2 THEN next_call ELSE greatest(next_call, clock_timestamp() + make_interval(secs => $3)) END,
		                     next_order = CASE WHEN $2 THEN greatest(next_order, clock_timestamp() + make_interval(secs => $3)) ELSE next_order END
		 WHERE number = $1`, shop, order, wait.Seconds())
	return err
}

// over says that Ping has told us about a payment a quarter of an hour after its time or later.
// If nobody had paid by then, we ask no more: money that still comes stands on Ping's list. A
// payment that its buyer has approved is not over before Ping knows what became of it.
const over = `coalesce(t.status = 'open' AND t.read_at > t.expires_at + interval '15 minutes', false)`

// unfinished are the top-ups whose end we do not know yet: they are open, or paid by somebody
// whom Ping still checks, or their order has to be repeated. One that its own shop does not
// know has an alarm of its own.
const unfinished = `t.payment_id <> '' AND (t.again OR t.status IN ('open', 'processing') AND NOT ` + over + `
	OR t.id IN (SELECT topup_id FROM ping_money WHERE state = 'checking'))`

// Unfinished takes one top-up of a shop that has to be asked about: it must be cancelled, or
// its time is over and we have not heard how it ended. An open one is read right after its
// time and once more a quarter of an hour later. Without an answer it comes again after five
// minutes at the earliest, later the longer it lasts. So does one that Ping still works on:
// its buyer has approved it, or he is checked. Nil when there is none.
func (l *Ledger) Unfinished(ctx context.Context, shop int64) (*TopUp, error) {
	return l.lookAt(ctx, shop, `NOT t.again AND `+unfinished+`
		AND (t.other_wallet OR now() > t.expires_at + CASE WHEN t.read_at > t.expires_at THEN interval '15 minutes' ELSE interval '30 seconds' END)
		AND (t.looked_at IS NULL OR t.looked_at < now() - greatest(interval '5 minutes', (now() - t.expires_at) / 4))`)
}

// Returned takes a top-up whose buyer is back from Ping and waits on our page, when its payment
// is worth a question: at most one in four seconds, however many pages are open. Nil when it is
// not, or when the workspace has no such top-up.
func (l *Ledger) Returned(ctx context.Context, workspace, id uuid.UUID) (*TopUp, error) {
	var shop int64
	err := l.pool.QueryRow(ctx, `SELECT shop FROM topup WHERE id = $1 AND workspace_id = $2`, id, workspace).Scan(&shop)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return l.lookAt(ctx, shop, `NOT t.again AND t.payment_id <> '' AND t.status IN ('open', 'processing') AND t.id = $2
		AND (t.looked_at IS NULL OR t.looked_at < now() - interval '4 seconds')`, id)
}

// ToRepeat takes one top-up of a shop whose order has to go to Ping once more, word for word,
// for its payment is lost there. An operator sets the mark (8.2 of the runbook), and Take
// removes it with the payment. Until then it comes again after five minutes. Nil when there
// is none.
func (l *Ledger) ToRepeat(ctx context.Context, shop int64) (*TopUp, error) {
	return l.lookAt(ctx, shop, `t.again AND t.payment_id <> '' AND (t.looked_at IS NULL OR t.looked_at < now() - interval '5 minutes')`)
}

// lookAt gives one top-up of a shop to one replica, the one that has waited longest.
func (l *Ledger) lookAt(ctx context.Context, shop int64, due string, args ...any) (*TopUp, error) {
	var t TopUp
	err := l.pool.QueryRow(ctx, `
		UPDATE topup t SET looked_at = clock_timestamp() FROM ping_shop s WHERE s.number = t.shop AND t.id = (
			SELECT t.id FROM topup t WHERE t.shop = $1 AND `+due+`
			 ORDER BY t.looked_at NULLS FIRST LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+topUpColumns, append([]any{shop}, args...)...).Scan(t.columns()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// ListDue says whether it is time to read the list of changed payments of a shop, and which
// part: from the end of the last one until two minutes ago. Whoever gets a yes has ten minutes.
func (l *Ledger) ListDue(ctx context.Context, shop int64) (from, until time.Time, due bool, err error) {
	err = l.pool.QueryRow(ctx, `
		UPDATE ping_shop SET list_claimed = now()
		 WHERE number = $1 AND CASE WHEN list_claimed IS NULL THEN list_until < now() - interval '1 day'
		                            ELSE list_claimed < now() - interval '10 minutes' END
		RETURNING list_until, now() - interval '2 minutes'`, shop).Scan(&from, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return from, until, false, nil
	}
	return from, until, err == nil, err
}

// ListRead remembers how far the list of a shop has been read, page by page: a list that is
// cut goes on there ten minutes later. With done the next one is due in a day.
func (l *Ledger) ListRead(ctx context.Context, shop int64, until time.Time, done bool) error {
	_, err := l.pool.Exec(ctx, `
		UPDATE ping_shop SET list_until = greatest(list_until, $2), list_claimed = CASE WHEN NOT $3 THEN list_claimed END
		 WHERE number = $1`, shop, until, done)
	return err
}

// ListRest says that something on the list could not be read. The list stays where it is and is
// read again in an hour, not at once: until somebody has looked it will be the same.
func (l *Ledger) ListRest(ctx context.Context, shop int64) error {
	_, err := l.pool.Exec(ctx, `UPDATE ping_shop SET list_claimed = now() + interval '50 minutes' WHERE number = $1`, shop)
	return err
}

// ListIsLate raises an alarm when the list of a shop was not read for two days, and nobody
// reads it right now: after a long time without a connection the first list is late, and good.
func (l *Ledger) ListIsLate(ctx context.Context, shop int64) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'ping_list_late', number || ' ' || list_until, 'The list of changed payments at Ping (' || address || ', wallet ' || wallet
		       || ') was last read until ' || list_until || '. Money whose message got lost since then is not credited. The log of billing-svc says why.'
		  FROM ping_shop WHERE number = $1 AND list_until < now() - interval '2 days'
		   AND (list_claimed IS NULL OR list_claimed < now() - interval '1 minute')
		    ON CONFLICT (kind, reference) DO NOTHING`, shop)
	return err
}

// Unread raises an alarm, once a day, as long as there are payments of a shop that are open,
// or paid and not done, and that we cannot ask about. Needs names what the connection to the
// shop lacks. When it lacks nothing, these are the ones that Ping has not told us about for
// an hour after their time.
func (l *Ledger) Unread(ctx context.Context, shop int64, needs string) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'ping_not_connected', concat_ws(' ', to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD'), $1::bigint, nullif($2::text, '')),
		       'Payments at Ping that are open, or paid and not done, and that cannot be asked about: ' || count(*) || '. The oldest is '
		       || (array_agg(t.payment_id || ' of workspace ' || t.workspace_id ORDER BY t.created_at))[1]
		       || '. Whoever paid one waits for his credit. ' || CASE $2::text WHEN '' THEN 'The connection is complete, but there is no answer about them: the log of billing-svc says why.'
		          ELSE 'The connection to the shop at ' || max(s.address) || ' with the wallet ' || max(s.wallet) || ' lacks: ' || $2::text || '.' END
		  FROM topup t JOIN ping_shop s ON s.number = t.shop
		 WHERE t.shop = $1 AND t.lost_at IS NULL AND `+unfinished+`
		   AND ($2 <> '' OR t.expires_at < now() - interval '1 hour' AND t.looked_at < now() - interval '1 minute'
		                AND (t.read_at IS NULL OR t.read_at < t.looked_at))
		HAVING count(*) > 0
		    ON CONFLICT (kind, reference) DO NOTHING`, shop, needs)
	return err
}

// ShopChanged raises an alarm, once a day, as long as payments of an older shop are not
// finished while the settings name another one. Keep says what has to stay for them.
func (l *Ledger) ShopChanged(ctx context.Context, old, now Shop, keep string) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'ping_shop_changed', to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD') || ' ' || $1::bigint || ' ' || $2::bigint,
		       'The settings name another shop at Ping now, and payments of the one before (' || $3::text || ', wallet ' || $4::text
		       || ') are not finished: ' || count(*) || '. They are still asked for there. ' || $5::text
		  FROM topup t WHERE t.shop = $1 AND t.lost_at IS NULL AND `+unfinished+`
		HAVING count(*) > 0
		    ON CONFLICT (kind, reference) DO NOTHING`, old.Number, now.Number, old.Address, old.Wallet, keep)
	return err
}

// lookAtMoney raises an alarm when the check of a payer takes longer than two days, and when
// Ping does not know that long what became of a payment that its buyer has approved.
func (l *Ledger) lookAtMoney(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'ping_unchecked', id, 'Ping has checked the payer of ' || id || ' (payment ' || payment_id
		       || ') for more than two days. The buyer waits for his credit. Ask Ping.'
		  FROM ping_money WHERE state = 'checking' AND first_seen < now() - interval '2 days'
		 UNION ALL
		SELECT 'ping_unchecked', payment_id, 'Payment ' || payment_id || ' of workspace ' || workspace_id || ' was approved by its buyer, '
		       || 'and Ping has not known for two days what became of it. He is told that it is being checked. Ask Ping.'
		  FROM topup WHERE status = 'processing' AND lost_at IS NULL AND created_at < now() - interval '2 days'
		    ON CONFLICT (kind, reference) DO NOTHING`)
	return err
}
