package payer

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
	"github.com/jackc/pgx/v5"
)

// The share of a build that its owner gets is never larger than this, in percent.
const largestShare = 85

// approval is a payout as the ledger approved it, with all that it stands on.
type approval struct {
	id      uuid.UUID
	owner   uuid.UUID
	wallet  string
	amount  int64
	network string
	stopped bool // his payouts are
	now     wallet
	builds  []build
	sent    *sent // instead of builds, when a customer sends from his balance
}

// sent is what a customer sends to his wallet.
type sent struct {
	amount int64 // as he said it
	gone   int64 // what the ledger took off the balance of his workspace for it, and did not give back
	frozen bool  // his workspace is
}

// wallet is the one that its owner signed for last.
type wallet struct {
	address, network, number, signature string
	message                             string // what a Ping wallet has signed, else empty
	usable                              bool
}

// proven says whether the wallet has signed that it is his.
func (w wallet) proven(site string, owner uuid.UUID) bool {
	if w.message != "" {
		return payoutwallet.CheckPing(site, w.address, w.network, w.number, w.message, w.signature) == nil
	}
	return payoutwallet.Check(site, owner, w.address, w.network, w.number, w.signature) == nil
}

// build is one that was charged in whole, or the part of one that a slice charged.
type build struct {
	id      string
	amount  int64
	owner   uuid.UUID
	orderer uuid.UUID
	charged int64
	price   int64 // by the ledger's own count: its minutes, each at the price that the hold has for it
	share   int64
	due     bool
	back    bool // the customer has his money back
	above   bool // all parts of the build are together more than was charged for it
}

// verdict is what becomes of an approval before anything is signed. Both are empty when it
// is right.
type verdict struct {
	back  string // the payout comes back to its owner, who reads this
	wrong string // the books do not add up: a person has to look, and nothing is paid
}

// check goes through an approval once more. It believes neither the sum nor the wallet that
// billing-svc wrote down: who can write to that table cannot make the owner's signature, nor
// a closed build with its charge, nor an entry of the ledger.
func (a approval) check(site string) verdict {
	if a.stopped {
		return verdict{back: "your payouts were stopped"}
	}
	if a.now.address != a.wallet || a.now.network != a.network || !a.now.usable {
		return verdict{back: "you changed your wallet"}
	}
	if a.network != "devnet" {
		return verdict{wrong: "it is not for the test network"}
	}
	if !a.now.proven(site, a.owner) {
		return verdict{wrong: "its owner did not sign for the wallet"}
	}
	if s := a.sent; s != nil {
		if s.frozen {
			return verdict{back: "your credit was frozen"}
		}
		if len(a.builds) > 0 || s.amount <= 0 || s.amount != a.amount || s.gone != a.amount {
			return verdict{wrong: "it is not what left the balance"}
		}
		return verdict{}
	}
	var sum int64
	for _, b := range a.builds {
		switch {
		case b.owner != a.owner:
			return verdict{wrong: "build " + b.id + " was not on his Mac"}
		case b.orderer == uuid.Nil || b.orderer == a.owner:
			return verdict{wrong: "build " + b.id + " was his own"}
		case b.back:
			return verdict{wrong: "build " + b.id + " was paid back to the customer"}
		case !b.due:
			return verdict{wrong: "build " + b.id + " is not payable yet"}
		case b.charged <= 0 || b.charged != b.price || b.above:
			return verdict{wrong: "build " + b.id + " was not charged like that"}
		case b.share > largestShare || b.amount > b.charged/100*largestShare+b.charged%100*largestShare/100:
			return verdict{wrong: "the share of build " + b.id + " is too large"}
		}
		sum += b.amount
	}
	if sum <= 0 || sum != a.amount {
		return verdict{wrong: "its builds do not add up to it"}
	}
	return verdict{}
}

// approval reads a payout. It is nil when the payout is not open any more.
func (t *turn) approval(ctx context.Context, id uuid.UUID) (*approval, error) {
	a := approval{id: id}
	rows, _ := t.db.Query(ctx, `
		SELECT p.owner_user_id, p.wallet, p.amount, p.network,
		       coalesce((SELECT s.stopped FROM owner_payout_stop s
		                 WHERE s.owner_user_id = p.owner_user_id ORDER BY s.id DESC LIMIT 1), false),
		       coalesce(w.wallet, ''), coalesce(w.network, ''), coalesce(w.number, ''),
		       coalesce(w.signature, ''), coalesce(w.message, ''), coalesce(w.usable, false)
		FROM owner_payout p
		LEFT JOIN payout_wallet_now w ON w.owner_user_id = p.owner_user_id AND w.network = p.network
		WHERE p.id = $1 AND p.paid_at IS NULL AND p.returned_at IS NULL`, id)
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (approval, error) {
		err := r.Scan(&a.owner, &a.wallet, &a.amount, &a.network, &a.stopped,
			&a.now.address, &a.now.network, &a.now.number, &a.now.signature, &a.now.message, &a.now.usable)
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("read a payout: %w", err)
	}
	if len(found) == 0 {
		return nil, nil
	}
	var s sent
	err = t.db.QueryRow(ctx, `
		SELECT s.amount, c.frozen_at IS NOT NULL, coalesce((
		       SELECT -sum(e.available) FROM credit_entry e
		        WHERE e.kind IN ('send', 'send_back') AND e.reference = s.id::text AND e.workspace_id = s.workspace_id), 0)::bigint
		FROM wallet_send s JOIN credit_account c ON c.workspace_id = s.workspace_id
		WHERE s.payout_id = $1`, id).Scan(&s.amount, &s.frozen, &s.gone)
	switch {
	case err == nil:
		a.sent = &s
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("read what a customer sends: %w", err)
	}
	// Of the minutes of a phone some count at the low price of its day. Neither those at the full
	// price nor all together may be more than the hold has, or a part says a dearer minute than was charged.
	rows, _ = t.db.Query(ctx, `
		SELECT i.build_id, i.amount, coalesce(e.owner_user_id, $2), coalesce(e.ordered_by, $2), e.charged,
		       h.price * (e.minutes - e.low_minutes) + h.low_price * e.low_minutes, e.share, e.payable_from <= now(), e.reversed_at IS NOT NULL,
		       (SELECT sum(x.minutes) > greatest(h.charged_minutes, h.earned_minutes)
		            OR sum(x.minutes - x.low_minutes) > greatest(h.charged_minutes - h.charged_low, h.earned_minutes - h.earned_low)
		        FROM earning x WHERE x.build_id = i.build_id)
		FROM owner_payout_item i
		JOIN earning e ON e.build_id = i.build_id AND e.part = i.part
		JOIN credit_hold h ON h.build_id = i.build_id
		WHERE i.payout_id = $1 AND i.held`, id, uuid.Nil)
	a.builds, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (b build, err error) {
		err = r.Scan(&b.id, &b.amount, &b.owner, &b.orderer, &b.charged, &b.price, &b.share, &b.due, &b.back, &b.above)
		return b, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the builds of a payout: %w", err)
	}
	return &a, nil
}
