package payer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
	"github.com/jackc/pgx/v5"
)

// So often is a payout tried that the chain refuses, before it comes back to its owner.
const tries = 3

// attempt is one signed transaction, stored with its bytes before it was sent.
type attempt struct {
	id        int64
	payout    uuid.UUID
	genesis   string
	signature string
	raw       []byte
	first     chain.Tip // the final block when it was signed
	last      uint64    // the height of the last block that can take it
	made      time.Time
}

// underway is every attempt of which the end is not known.
func (t *turn) underway(ctx context.Context) ([]attempt, error) {
	rows, _ := t.db.Query(ctx, `
		SELECT id, payout_id, genesis, signature, raw, first_slot, first_height, last_height, created_at
		FROM payout_attempt WHERE outcome = '' ORDER BY id`)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (a attempt, err error) {
		err = r.Scan(&a.id, &a.payout, &a.genesis, &a.signature, &a.raw, &a.first.Slot, &a.first.Height, &a.last, &a.made)
		return a, err
	})
}

// follow asks the chain what became of an attempt.
func (t *turn) follow(ctx context.Context, a attempt, final chain.Tip) error {
	if a.genesis != t.chain.Genesis() {
		t.alarm(ctx, "attempt "+a.signature, "A payout was sent on another chain than the settings name now. "+
			"It stays open until they name that chain again: "+a.signature)
		return nil
	}
	state, why, err := t.chain.Status(ctx, a.signature, final.Slot)
	if err != nil {
		return err
	}
	switch state {
	case chain.Landed:
		return t.end(ctx, a, "paid", "")
	case chain.Refused:
		return t.end(ctx, a, "failed", why)
	case chain.Underway:
		return t.exec(ctx, `UPDATE payout_attempt SET missed_at = NULL WHERE id = $1 AND missed_at IS NOT NULL`, a.id)
	}
	// Nobody knows it. As long as a block can still take it, the same bytes go out again: the
	// chain takes them once, however often they come.
	if final.Height <= a.last {
		return t.send(ctx, a.id, a.raw)
	}
	// It cannot count any more, if this node would know it. One that has lost the blocks of
	// that time is no witness.
	witness, err := t.chain.Remembers(ctx, a.first, final)
	if err != nil {
		return err
	}
	if !witness {
		if time.Since(a.made) >= t.set.Late {
			t.alarm(ctx, "attempt "+a.signature, "The node of the payouts does not reach back to a payout whose end is not known. "+
				"It is not sent again until a node that still has the blocks of that time was asked: "+a.signature)
		}
		return t.exec(ctx, `UPDATE payout_attempt SET missed_at = NULL WHERE id = $1 AND missed_at IS NOT NULL`, a.id)
	}
	// Two looks have to say so.
	return t.exec(ctx, `
		UPDATE payout_attempt SET missed_at = coalesce(missed_at, now()),
		       outcome  = CASE WHEN missed_at <= now() - $2::interval THEN 'lost' ELSE '' END,
		       ended_at = CASE WHEN missed_at <= now() - $2::interval THEN now() END
		WHERE id = $1 AND outcome = ''`, a.id, t.set.Second)
}

func (t *turn) exec(ctx context.Context, sql string, args ...any) error {
	_, err := t.db.Exec(ctx, sql, args...)
	return err
}

// send gives a stored transaction to the node. That it does not take it means nothing: it may
// have it already, or have lost the answer. The next look at the chain decides.
func (t *turn) send(ctx context.Context, id int64, raw []byte) error {
	if err := t.chain.Send(ctx, raw); err != nil {
		t.log.WarnContext(ctx, "the node did not take a payout; it goes out again", "attempt", id, "err", err)
	}
	return t.exec(ctx, `UPDATE payout_attempt SET sent_at = coalesce(sent_at, now()), missed_at = NULL
		WHERE id = $1 AND (sent_at IS NULL OR missed_at IS NOT NULL)`, id)
}

// end writes down what the final chain says. A payout that it refused three times comes back.
func (t *turn) end(ctx context.Context, a attempt, outcome, why string) error {
	return pgx.BeginFunc(ctx, t.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payout_attempt SET outcome = $2, why = $3, ended_at = now()
			WHERE id = $1 AND outcome = ''`, a.id, outcome, why)
		if err != nil || outcome == "paid" {
			return err
		}
		var failed int
		err = tx.QueryRow(ctx, `SELECT count(*) FROM payout_attempt WHERE payout_id = $1 AND outcome = 'failed'`, a.payout).Scan(&failed)
		if err != nil || failed < tries {
			return err
		}
		if _, err = tx.Exec(ctx, `SELECT payout_return($1, $2)`, a.payout, "the network refused it"); err != nil {
			return err
		}
		return alarm(ctx, tx, "payout "+a.payout.String(),
			fmt.Sprintf("The chain refused a payout %d times, and it came back to its owner. The last reason: %s", failed, why))
	})
}

// back returns a payout to its owner: its builds can be paid out again.
func (t *turn) back(ctx context.Context, id uuid.UUID, reason string) error {
	t.log.InfoContext(ctx, "a payout comes back", "payout", id, "reason", reason)
	return t.exec(ctx, `SELECT payout_return($1, $2)`, id, reason)
}

// pay signs, stores and sends one payout, when all that was approved still holds.
func (t *turn) pay(ctx context.Context, id uuid.UUID, final chain.Tip) error {
	a, err := t.approval(ctx, id)
	if err != nil || a == nil {
		return err
	}
	switch v := a.check(t.set.Site); {
	case v.wrong != "":
		t.alarm(ctx, "payout "+id.String(), "A payout was approved that is not right, and it is not sent: "+v.wrong+".")
		return nil
	case v.back != "":
		return t.back(ctx, id, v.back)
	}
	address, err := payoutwallet.Address(a.wallet)
	if err != nil {
		return err
	}
	if fits, err := t.withinTheDay(ctx, a); err != nil || !fits {
		return err
	}
	account, err := t.chain.Account(ctx, address, final.Slot)
	if err != nil {
		return err
	}
	if account.Trouble != "" {
		return t.back(ctx, id, account.Trouble)
	}
	if !account.There {
		if open, err := t.mayOpen(ctx, a); err != nil || !open {
			return err
		}
	}
	lamports, err := t.cost(ctx, a, !account.There, final)
	if err != nil || lamports == 0 {
		return err
	}
	transfer := chain.Transfer{Wallet: address, Amount: uint64(a.amount), Opens: !account.There}
	refused, err := t.chain.Try(ctx, transfer)
	if err != nil {
		return err
	}
	if refused != "" {
		if t.refused[id]++; t.refused[id] < tries {
			t.log.WarnContext(ctx, "the chain would refuse a payout", "payout", id, "reason", refused)
			return nil
		}
		t.alarm(ctx, "payout "+id.String(), "The chain would refuse a payout, and it came back to its owner: "+refused)
		return t.back(ctx, id, "the network refused it")
	}
	signed, err := t.chain.Sign(ctx, transfer)
	if err != nil {
		return err
	}
	// Written before it is sent: whatever is lost from here on, these bytes and no others go
	// out until the chain has decided about them. Not into books that were taken back since the
	// round began: the next round says so.
	var attempt int64
	err = t.db.QueryRow(ctx, `
		INSERT INTO payout_attempt (payout_id, sender, wallet, account, amount, opens, lamports, genesis,
		                            signature, raw, first_slot, first_height, last_height)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
		WHERE $14::bigint = 0 OR EXISTS (SELECT FROM payout_attempt WHERE id = $14 AND signature = $15) RETURNING id`,
		id, t.chain.Wallet(), a.wallet, account.Address, a.amount, !account.There, lamports, t.chain.Genesis(),
		signed.Signature, signed.Raw, signed.First.Slot, signed.First.Height, signed.Last,
		t.last.id, t.last.signature).Scan(&attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("the books have lost the payout before it")
	}
	if err != nil {
		return err
	}
	t.last.id, t.last.signature = attempt, signed.Signature
	return t.send(ctx, attempt, signed.Raw)
}

// withinTheDay holds a payout against the limits of payout-svc itself.
func (t *turn) withinTheDay(ctx context.Context, a *approval) (bool, error) {
	var owner, all int64
	err := t.db.QueryRow(ctx, `
		SELECT coalesce(sum(a.amount) FILTER (WHERE p.owner_user_id = $1), 0), coalesce(sum(a.amount), 0)
		FROM payout_attempt a JOIN owner_payout p ON p.id = a.payout_id
		WHERE a.outcome IN ('', 'paid') AND a.day = (now() AT TIME ZONE 'UTC')::date`, a.owner).Scan(&owner, &all)
	switch {
	case err != nil:
		return false, err
	case a.amount > t.set.OwnerPerDay || a.amount > t.set.AllPerDay:
		t.alarm(ctx, "payout "+a.id.String(), "A payout is larger than payout-svc may send in a day. It waits.")
		return false, nil
	case all+a.amount > t.set.AllPerDay:
		t.alarm(ctx, "limit", "payout-svc has sent as much today as it may. The other payouts wait for tomorrow.")
		return false, nil
	}
	return owner+a.amount <= t.set.OwnerPerDay, nil
}

// mayOpen says whether we pay for the account of a wallet that has none for the token. We do
// it once for a wallet, for ever: who closes the account keeps what we paid for it. When we do
// not, the payout comes back.
func (t *turn) mayOpen(ctx context.Context, a *approval) (bool, error) {
	var opening, opened, lately bool
	err := t.db.QueryRow(ctx, `
		SELECT coalesce(bool_or(a.wallet = $1 AND a.outcome = ''), false),
		       coalesce(bool_or(a.wallet = $1 AND a.outcome = 'paid'), false),
		       coalesce(bool_or(p.owner_user_id = $2 AND a.created_at > now() - interval '30 days'), false)
		FROM payout_attempt a JOIN owner_payout p ON p.id = a.payout_id
		WHERE a.opens AND a.outcome IN ('', 'paid') AND (a.wallet = $1 OR p.owner_user_id = $2)`, a.wallet, a.owner).
		Scan(&opening, &opened, &lately)
	switch {
	case err != nil:
		return false, err
	case opened:
		return false, t.back(ctx, a.id, "the GRID account of your wallet was closed, and we open it only once: open it again in your wallet")
	case opening:
		return false, nil // its account is being opened by another payout
	case lately:
		return false, t.back(ctx, a.id, "we opened a GRID account for you less than 30 days ago: open the one of this wallet yourself, or wait")
	}
	return true, nil
}

// cost is what a transfer takes from us in lamports, and 0 when it has to wait: for the next
// day, or for somebody to fill the wallet.
func (t *turn) cost(ctx context.Context, a *approval, opens bool, final chain.Tip) (int64, error) {
	own, err := t.chain.Own(ctx, final.Slot)
	if err != nil {
		return 0, err
	}
	if own.Trouble != "" {
		t.alarm(ctx, "token", "Nothing goes out: "+own.Trouble)
		return 0, nil
	}
	rent, keep, err := t.chain.Rent(ctx, own)
	if err != nil {
		return 0, err
	}
	cost := int64(chain.Fee)
	if opens {
		cost += int64(rent)
	}
	var today, sends, lamports, grid, open int64
	err = t.db.QueryRow(ctx, `
		SELECT coalesce(sum(a.lamports) FILTER (WHERE a.outcome <> 'lost' AND a.day = (now() AT TIME ZONE 'UTC')::date), 0),
		       coalesce(sum(a.lamports) FILTER (WHERE a.outcome <> 'lost' AND a.day = (now() AT TIME ZONE 'UTC')::date AND s.id IS NOT NULL), 0),
		       coalesce(sum(a.lamports) FILTER (WHERE a.outcome = ''), 0),
		       coalesce(sum(a.amount) FILTER (WHERE a.outcome = ''), 0),
		       count(*) FILTER (WHERE a.outcome = '')
		FROM payout_attempt a LEFT JOIN wallet_send s ON s.payout_id = a.payout_id`).Scan(&today, &sends, &lamports, &grid, &open)
	if err != nil {
		return 0, err
	}
	if today+cost > t.set.LamportsPerDay {
		t.alarm(ctx, "fees", "The fees of today are used up. The payouts that are left wait for tomorrow.")
		return 0, nil
	}
	// Whoever sends from a balance needs no work for it. So the owners keep half of the day.
	if a.sent != nil && sends+cost > t.set.LamportsPerDay/2 {
		t.alarm(ctx, "fees of sends", "What customers send has used up its half of the fees of today. What else they send waits for tomorrow; owners are still paid.")
		return 0, nil
	}
	// What is under way may be off the balance already: it is taken off once more, so a payout
	// can wait for a moment that would fit, never the other way round.
	if int64(own.Lamports)-lamports-cost < int64(keep) || int64(own.Grid)-grid < a.amount {
		if open == 0 {
			t.alarm(ctx, "empty", fmt.Sprintf("The paying wallet has too little for a payout: %d lamports and %d of the smallest part of a GRID. The payouts wait.",
				own.Lamports, own.Grid))
		}
		return 0, nil
	}
	return cost, nil
}
