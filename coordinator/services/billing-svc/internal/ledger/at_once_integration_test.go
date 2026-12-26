//go:build integration

package ledger

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Everything at the same moment: approvals, sends, refunds, repeated closes, stops, freezes, other
// wallets, signatures and their ends. Each may be refused; afterwards the books have to be right.
func TestEverythingAtOnce(t *testing.T) {
	limits := wide
	limits.Payouts, limits.PayoutEvery = true, time.Microsecond
	limits.PayoutMin, limits.PayoutOwnerPerDay, limits.PayoutAllPerDay = Grid, 1000*Grid, 100_000*Grid
	l := fresh(t, limits)
	ctx, mac := context.Background(), uuid.New()
	type person struct {
		id, ws, orderer uuid.UUID
		builds          []string
		wallets         [2]aWallet
	}
	people := make([]*person, 12)
	for i := range people {
		p := &person{id: uuid.New(), ws: l.funded(t, 100_000), orderer: uuid.New(), wallets: [2]aWallet{newWallet(), newWallet()}}
		for range 12 {
			b := l.reserved(t, p.ws, 60)
			l.closed(t, b, p.ws, ranFor(10*time.Minute, mac, p.id, p.orderer))
			p.builds = append(p.builds, b)
		}
		l.setUsable(t, p.id, p.wallets[0])
		people[i] = p
	}

	var refused atomic.Int64
	see := func(what string, err error) {
		var no *Refusal
		var pg *pgconn.PgError
		switch {
		case err == nil || errors.As(err, &no) || errors.Is(err, pgx.ErrNoRows):
		case errors.As(err, &pg) && (pg.Code == "P0001" || pg.Code == "23505"): // a guard of the database
			refused.Add(1)
		default: // also a deadlock
			t.Errorf("%s: %v", what, err)
		}
	}
	var wg sync.WaitGroup
	var onePayer sync.Mutex // payout-svc holds a lock of the database for that
	for g := range 24 {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(g), 26))
			for range 120 {
				p := people[r.IntN(len(people))]
				b := p.builds[r.IntN(len(p.builds))]
				switch r.IntN(10) {
				case 0, 1:
					see("approve", l.approve(ctx, p.id))
				case 2:
					if r.IntN(4) == 0 {
						_, err := l.Refund(ctx, b, who, "a test")
						see("refund", err)
					}
				case 3:
					_, err := l.Close(ctx, b, p.ws, ranFor(10*time.Minute, mac, p.id, p.orderer))
					see("close", err)
				case 8:
					w, err := l.WalletOf(ctx, p.id)
					see("wallet", err)
					_, err = l.Send(ctx, uuid.New(), p.ws, p.id, Grid*int64(1+r.IntN(50)), w.ID)
					see("send", err)
				case 9:
					see("freeze", l.Freeze(ctx, p.ws, r.IntN(3) == 0, who, "a test"))
				case 4:
					see("stop", l.StopPayouts(ctx, p.id, r.IntN(2) == 0, who, "a test"))
				case 5:
					w := p.wallets[r.IntN(2)]
					ask, err := l.AskWallet(ctx, p.id, w.address)
					see("ask", err)
					see("set", l.SetWallet(ctx, p.id, w.address, ask.Number, w.sign(ask.Text), ""))
				case 6:
					onePayer.Lock()
					var o aPayout
					err := l.pool.QueryRow(ctx, `SELECT id, wallet, amount FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL ORDER BY random() LIMIT 1`).
						Scan(&o.ID, &o.Wallet, &o.Amount)
					if err == nil {
						_, err = attempt(ctx, l.pool, o, false)
					}
					see("attempt", err)
					onePayer.Unlock()
				case 7:
					onePayer.Lock()
					_, err := l.pool.Exec(ctx, `
						UPDATE payout_attempt SET outcome = $1, ended_at = now()
						 WHERE id = (SELECT id FROM payout_attempt WHERE outcome = '' ORDER BY random() LIMIT 1) AND outcome = ''`,
						[]string{"paid", "lost", "failed"}[r.IntN(3)])
					see("end", err)
					if r.IntN(3) == 0 {
						_, err = l.pool.Exec(ctx, `SELECT payout_return(id, 'a test') FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL ORDER BY random() LIMIT 1`)
						see("return", err)
					}
					onePayer.Unlock()
				}
			}
		})
	}
	wg.Wait()

	for what, wrong := range map[string]string{
		"refunded and paid":                    `earning e JOIN owner_payout_item i ON i.build_id = e.build_id AND i.held WHERE e.reversed_at IS NOT NULL`,
		"in two payouts":                       `(SELECT build_id FROM owner_payout_item WHERE held GROUP BY build_id HAVING count(*) > 1) x`,
		"two open payouts of one owner":        `(SELECT owner_user_id FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL GROUP BY 1 HAVING count(*) > 1) x`,
		"a refund that took nothing back":      `credit_entry c JOIN earning e ON e.build_id = c.reference WHERE c.kind = 'refund' AND e.reversed_at IS NULL`,
		"returned with an attempt that counts": `owner_payout p JOIN payout_attempt a ON a.payout_id = p.id AND a.outcome IN ('', 'paid') WHERE p.returned_at IS NOT NULL`,
		"paid without an attempt":              `owner_payout p WHERE p.paid_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM payout_attempt a WHERE a.payout_id = p.id AND a.outcome = 'paid' AND a.signature = p.signature)`,
		"two attempts that count":              `(SELECT payout_id FROM payout_attempt WHERE outcome IN ('', 'paid') GROUP BY payout_id HAVING count(*) > 1) x`,
		"sent and never off the balance":       `wallet_send s WHERE NOT EXISTS (SELECT 1 FROM credit_entry e WHERE e.kind = 'send' AND e.reference = s.id::text AND e.available = -s.amount)`,
		"back in the balance and paid":         `wallet_send s JOIN owner_payout p ON p.id = s.payout_id JOIN credit_entry e ON e.kind = 'send_back' AND e.reference = s.id::text WHERE p.returned_at IS NULL`,
		"to the wallet of another owner":       `payout_attempt a JOIN owner_payout p ON p.id = a.payout_id JOIN payout_wallet_of w ON w.wallet = a.wallet WHERE w.owner_user_id <> p.owner_user_id`,
	} {
		if n := l.count(t, wrong); n != 0 {
			t.Errorf("%s: %d", what, n)
		}
	}
	paid, returned, refunds := l.count(t, `owner_payout WHERE paid_at IS NOT NULL`), l.count(t, `owner_payout WHERE returned_at IS NOT NULL`), l.count(t, `credit_entry WHERE kind = 'refund'`)
	t.Logf("%d payouts, %d paid, %d came back, %d refunds, %d times a guard said no", l.count(t, `owner_payout`), paid, returned, refunds, refused.Load())
	sent, came := l.count(t, `wallet_send`), l.count(t, `credit_entry WHERE kind = 'send_back'`)
	t.Logf("%d sends, %d came back", sent, came)
	if paid == 0 || returned == 0 || refunds == 0 || sent == 0 || came == 0 {
		t.Error("the test has not tried what it is there for")
	}
}
