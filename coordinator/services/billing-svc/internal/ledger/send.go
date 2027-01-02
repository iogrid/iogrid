package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A customer sends GRID from the balance of his workspace to his own wallet
// (docs/adr/0004-paying-for-builds.md, section 9). It leaves the balance here, in the
// transaction that approves it. From there on it is a payout like that of an owner: payout-svc
// signs it, and it ends paid, or it is returned and stands in the balance again.

// What somebody can send with one press, and how often in 24 hours: each one costs us a fee.
const (
	LeastSend   = Grid
	sendsPerDay = 10
)

// The states of a Send.
const (
	SendUnderway = "on_its_way"
	SendArrived  = "arrived"
	SendCameBack = "came_back"
)

// Send is GRID that somebody sent from a balance to his wallet.
type Send struct {
	ID        uuid.UUID
	Amount    int64
	EndsIn    string // the last four characters of the wallet
	State     string
	At        time.Time
	Signature *string // of the transfer, once it is final on the chain
	Reason    string  // why it came back
}

// Sending is what somebody can send from a workspace now.
type Sending struct {
	Offered bool
	Most    int64 // what he can send at once, with all that follows taken into account
	Waits   int64 // of the balance: tokens that were bought so lately that they have to wait
	Today   int64 // the room that is left today
	Last    *Send // his last one from this workspace
}

// sentBy finds what somebody sent.
const sentBy = `
	SELECT s.id, s.amount, right(p.wallet, 4), CASE WHEN p.paid_at IS NOT NULL THEN 'arrived'
	       WHEN p.returned_at IS NOT NULL THEN 'came_back' ELSE 'on_its_way' END, p.created_at, p.signature, p.return_reason
	  FROM wallet_send s JOIN owner_payout p ON p.id = s.payout_id `

func sent(ctx context.Context, db querier, where string, args ...any) (*Send, error) {
	var s Send
	err := db.QueryRow(ctx, sentBy+where, args...).Scan(&s.ID, &s.Amount, &s.EndsIn, &s.State, &s.At, &s.Signature, &s.Reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &s, err
}

// Sending says what a member may send from this workspace to his wallet.
func (l *Ledger) Sending(ctx context.Context, workspace, by uuid.UUID) (Sending, error) {
	out := Sending{Offered: l.limits.Payouts}
	if !out.Offered {
		return out, nil
	}
	err := pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var available int64
		err := tx.QueryRow(ctx, `SELECT available FROM credit_account WHERE workspace_id = $1 AND frozen_at IS NULL`, workspace).Scan(&available)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if out.Waits, err = l.boughtLately(ctx, tx, workspace, available); err != nil {
			return err
		}
		if out.Today, err = l.roomToSend(ctx, tx, by); err != nil {
			return err
		}
		stays, err := startLeft(ctx, tx, workspace, available)
		if err != nil {
			return err
		}
		out.Most = max(min(available-out.Waits-stays, out.Today), 0)
		out.Last, err = sent(ctx, tx, `WHERE s.workspace_id = $1 AND p.owner_user_id = $2 ORDER BY p.created_at DESC LIMIT 1`, workspace, by)
		return err
	})
	return out, err
}

// boughtLately is how much of the balance has to wait, because a payment can still be found
// wrong. What was spent since counts as spent from the older credit.
func (l *Ledger) boughtLately(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, available int64) (int64, error) {
	var bought int64
	err := tx.QueryRow(ctx, `
		SELECT coalesce(sum(available), 0)::bigint FROM credit_entry
		 WHERE workspace_id = $1 AND kind = 'topup' AND created_at > clock_timestamp() - $2::interval`,
		workspace, l.limits.SendAge).Scan(&bought)
	return max(min(bought, available), 0), err
}

// roomToSend is what the limits of today leave for this person: those of the payouts, which count
// what he and all others were paid too. All sends together take at most half of the day, so that
// owners get what they have earned, however much is sent.
func (l *Ledger) roomToSend(ctx context.Context, tx pgx.Tx, by uuid.UUID) (int64, error) {
	var sends int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM wallet_send s JOIN owner_payout p ON p.id = s.payout_id
		WHERE p.owner_user_id = $1 AND p.created_at > now() - interval '24 hours'`, by).Scan(&sends); err != nil || sends >= sendsPerDay {
		return 0, err
	}
	d, err := l.paidToday(ctx, tx, by)
	return max(min(l.limits.PayoutOwnerPerDay-d.own, l.limits.PayoutAllPerDay-d.all, l.limits.PayoutAllPerDay/2-d.sent), 0), err
}

// Send takes an amount off the balance of a workspace and approves its way to the wallet of the
// member who sends it, once for an id. wallet is the one that he saw when he pressed the button.
func (l *Ledger) Send(ctx context.Context, id, workspace, by uuid.UUID, amount, wallet int64) (*Send, error) {
	if !l.limits.Payouts {
		return nil, &Refusal{Code: NotOffered, Message: "nothing can be sent to a wallet here"}
	}
	var out *Send
	var no *Refusal
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		// The same order as everywhere: the payouts, the wallet, the account.
		if err := lockPayouts(ctx, tx); err != nil {
			return err
		}
		if err := lockWallet(ctx, tx, by); err != nil {
			return err
		}
		a, err := lockAccount(ctx, tx, workspace)
		if err != nil {
			return err
		}
		if out, err = sent(ctx, tx, `WHERE s.id = $1 AND s.workspace_id = $2 AND s.amount = $3 AND p.owner_user_id = $4`,
			id, workspace, amount, by); err != nil || out != nil {
			return err // the same call again: what became of it
		}
		to, err := walletOf(ctx, tx, by)
		if err != nil {
			return err
		}
		if no, err = l.againstSend(ctx, tx, id, workspace, by, a, amount, wallet, to); no != nil || err != nil {
			return err
		}
		var payout uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, wallet, amount, network) VALUES ($1, $2, $3, $4) RETURNING id`,
			by, to.Address, amount, Network).Scan(&payout); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO wallet_send (id, workspace_id, payout_id, amount) VALUES ($1, $2, $3, $4)`,
			id, workspace, payout, amount); err != nil {
			return err
		}
		if err := post(ctx, tx, entry{workspace, "send", id.String(), -amount, 0, by.String(), "to " + to.Address}); err != nil {
			return err
		}
		out, err = sent(ctx, tx, `WHERE s.id = $1`, id)
		return err
	})
	if err == nil && no != nil {
		return nil, no
	}
	return out, err
}

// againstSend says why this is not sent. The locks of Send are held.
func (l *Ledger) againstSend(ctx context.Context, tx pgx.Tx, id, workspace, by uuid.UUID, a account, amount, wallet int64, to Wallet) (*Refusal, error) {
	var known, stopped, underway bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM wallet_send WHERE id = $1),
		       coalesce((SELECT stopped FROM owner_payout_stop WHERE owner_user_id = $2 ORDER BY id DESC LIMIT 1), false),
		       EXISTS (SELECT 1 FROM owner_payout WHERE owner_user_id = $2 AND paid_at IS NULL AND returned_at IS NULL)`,
		id, by).Scan(&known, &stopped, &underway); err != nil {
		return nil, err
	}
	switch {
	case known:
		return &Refusal{Code: OtherContent, Message: "this was sent already, with another amount or by somebody else"}, nil
	case amount < LeastSend:
		return &Refusal{Code: TooLittle, Message: "the least that can be sent is " + GridText(LeastSend)}, nil
	case a.frozen:
		return &Refusal{Code: AccountFrozen, Message: "the credit of this workspace is frozen"}, nil
	case stopped:
		return &Refusal{Code: PayoutsStopped, Message: "nothing is sent to your wallet, because an operator has stopped it"}, nil
	case to.ID == 0 || to.ID != wallet:
		return &Refusal{Code: WalletChanged, Message: "this is not your wallet any more. Look which one is connected"}, nil
	case !to.Usable:
		return &Refusal{Code: WalletWaits, Message: "your wallet is new: nothing is sent to it before " + to.UsableAt.UTC().Format("15:04 UTC on 2 January")}, nil
	case underway:
		return &Refusal{Code: SendOpen, Message: "something is on its way to your wallet already. Send the next one when it has arrived"}, nil
	case amount > a.available:
		return &Refusal{Code: InsufficientCredit, Message: "there is less in the balance", Needed: amount, Available: a.available}, nil
	}
	waits, err := l.boughtLately(ctx, tx, workspace, a.available)
	if err != nil {
		return nil, err
	}
	if amount > a.available-waits {
		return &Refusal{Code: TokensTooNew, Message: "of the balance " + GridText(waits) + " were bought a moment ago and can be sent a little later"}, nil
	}
	stays, err := startLeft(ctx, tx, workspace, a.available)
	if err != nil {
		return nil, err
	}
	if amount > a.available-waits-stays {
		return &Refusal{Code: NotPossible, Message: "of the balance " + GridText(stays) + " are a present for the VPN and cannot be sent"}, nil
	}
	room, err := l.roomToSend(ctx, tx, by)
	if err != nil {
		return nil, err
	}
	if amount > room {
		return &Refusal{Code: DailyLimitReached, Message: "today " + GridText(room) + " more can be sent"}, nil
	}
	return nil, nil
}

// lockSends keeps the accounts from which an owner has something on its way, before his payouts
// are locked: whoever books takes the account first. His wallet is locked, so nothing new comes.
func lockSends(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		SELECT 1 FROM credit_account
		 WHERE workspace_id IN (SELECT s.workspace_id FROM wallet_send s JOIN owner_payout p ON p.id = s.payout_id
		                         WHERE p.owner_user_id = $1 AND p.paid_at IS NULL AND p.returned_at IS NULL)
		 ORDER BY workspace_id FOR UPDATE`, owner)
	if err != nil {
		return fmt.Errorf("the accounts that he sent from: %w", err)
	}
	return nil
}
