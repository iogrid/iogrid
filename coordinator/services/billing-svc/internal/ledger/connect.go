package ledger

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

// How a person connects his Ping wallet (docs/adr/0009-providers-earn.md, section 5.1): his page
// gets an ask, Ping brings the proof that a wallet has signed it, and the same page asks him
// whether it is his. Whoever sees the ask on a screen can answer it with a wallet of his own, so
// nothing but that yes makes the wallet his.

// The states of a Connecting.
const (
	AskWaits     = "waiting"   // no wallet has answered
	AskProven    = "proven"    // one has: he has to say yes
	AskConnected = "connected" // he has said it
	AskTooOld    = "too_old"   // or he has said no, or his page has made a newer one
)

// connectFor is how long an ask is good for a wallet, and then its proof for his yes.
const connectFor = 10 * time.Minute

// Connecting is one ask, as the page that made it sees it.
type Connecting struct {
	ID         uuid.UUID // only that page has it
	State      string
	Link       string // while it waits: what opens Ping
	StartsWith string // the first four characters of the wallet that has answered
	EndsIn     string // and the last four: a wallet with the same last four alone is soon made
	Until      time.Time
}

// Proof is the answer of a Ping wallet to an ask.
type Proof struct {
	Ask, Network, Address, Message, Signature string
}

// ConnectsPing says whether a Ping wallet can be connected here.
func (l *Ledger) ConnectsPing() bool { return l.limits.PingConnect != "" }

// AskPing makes a new ask. The one before it is no longer good.
func (l *Ledger) AskPing(ctx context.Context, owner uuid.UUID) (Connecting, error) {
	if !l.ConnectsPing() {
		return Connecting{}, &Refusal{Code: NotOffered, Message: "a Ping wallet cannot be connected here"}
	}
	id := uuid.New()
	if _, err := l.pool.Exec(ctx, `
		INSERT INTO wallet_connect (owner_user_id, id, ask) VALUES ($1, $2, $3)
		    ON CONFLICT (owner_user_id) DO UPDATE
		   SET id = excluded.id, ask = excluded.ask, made_at = now(), wallet = NULL, message = NULL,
		       signature = NULL, proven_at = NULL, connected_at = NULL`,
		owner, id, (rand.Text() + rand.Text())[:32]); err != nil {
		return Connecting{}, err
	}
	return l.Connecting(ctx, owner, id)
}

// Connecting returns an ask of this person.
func (l *Ledger) Connecting(ctx context.Context, owner, id uuid.UUID) (Connecting, error) {
	c := Connecting{ID: id}
	var ask string
	err := l.pool.QueryRow(ctx, `
		SELECT CASE WHEN connected_at IS NOT NULL                                   THEN 'connected'
		            WHEN coalesce(proven_at, made_at) <= now() - $3::interval       THEN 'too_old'
		            WHEN proven_at IS NOT NULL THEN 'proven' ELSE 'waiting' END,
		       ask, coalesce(left(wallet, 4), ''), coalesce(right(wallet, 4), ''), coalesce(proven_at, made_at) + $3::interval
		  FROM wallet_connect WHERE owner_user_id = $1 AND id = $2`, owner, id, connectFor).
		Scan(&c.State, &ask, &c.StartsWith, &c.EndsIn, &c.Until)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connecting{ID: id, State: AskTooOld}, nil
	}
	if c.State == AskWaits {
		c.Link = l.limits.PingConnect + "?to=iogrid&ask=" + ask
	}
	return c, err
}

// TakeProof keeps the wallet that has signed an ask. The first one counts, and may come again.
func (l *Ledger) TakeProof(ctx context.Context, p Proof) error {
	var no *Refusal
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		var good bool
		var has string
		err := tx.QueryRow(ctx, `
			SELECT made_at > now() - $2::interval, coalesce(wallet, '') FROM wallet_connect WHERE ask = $1 FOR UPDATE`,
			p.Ask, connectFor).Scan(&good, &has)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			no = &Refusal{Code: UnknownAsk, Message: "nobody has asked for this"}
			return nil
		case err != nil:
			return err
		case !good:
			no = &Refusal{Code: AskExpired, Message: "this ask is too old"}
			return nil
		case has != "" && has != p.Address:
			no = &Refusal{Code: AskAnswered, Message: "another wallet has answered this ask"}
			return nil
		case p.Network != Network || payoutwallet.CheckPing(l.limits.Site, p.Address, Network, p.Ask, p.Message, p.Signature) != nil:
			no = &Refusal{Code: BadProof, Message: "this does not prove the wallet"}
			return nil
		case has != "":
			return nil
		}
		_, err = tx.Exec(ctx, `
			UPDATE wallet_connect SET wallet = $2, message = $3, signature = $4, proven_at = now() WHERE ask = $1`,
			p.Ask, p.Address, p.Message, p.Signature)
		return err
	})
	if err == nil && no != nil {
		return no
	}
	return err
}

// ConnectPing is his yes: the wallet that has answered the ask becomes his, under the rules of
// SetWallet. The same call again changes nothing.
func (l *Ledger) ConnectPing(ctx context.Context, owner, id uuid.UUID, mailTo string) error {
	return l.wallet(ctx, owner, func(tx pgx.Tx, now Wallet) (*Refusal, error) {
		var p Proof
		var proven, done, good bool
		err := tx.QueryRow(ctx, `
			SELECT ask, coalesce(wallet, ''), coalesce(message, ''), coalesce(signature, ''),
			       proven_at IS NOT NULL, connected_at IS NOT NULL, coalesce(proven_at, made_at) > now() - $3::interval
			  FROM wallet_connect WHERE owner_user_id = $1 AND id = $2 FOR UPDATE`, owner, id, connectFor).
			Scan(&p.Ask, &p.Address, &p.Message, &p.Signature, &proven, &done, &good)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || err == nil && !done && !good:
			return &Refusal{Code: AskExpired, Message: "that took too long. Connect the wallet once more"}, nil
		case err != nil || done:
			return nil, err
		case !proven:
			return &Refusal{Code: NotProven, Message: "no wallet has answered yet"}, nil
		}
		if no, err := l.put(ctx, tx, now, owner, p.Address, p.Ask, p.Signature, p.Message, mailTo); no != nil || err != nil {
			return no, err
		}
		_, err = tx.Exec(ctx, `UPDATE wallet_connect SET connected_at = now() WHERE owner_user_id = $1`, owner)
		return nil, err
	})
}

// DropPing is his no, or that he gives up: nothing of the ask is kept.
func (l *Ledger) DropPing(ctx context.Context, owner, id uuid.UUID) error {
	_, err := l.pool.Exec(ctx,
		`DELETE FROM wallet_connect WHERE owner_user_id = $1 AND id = $2 AND connected_at IS NULL`, owner, id)
	return err
}

// EndWallet disconnects the wallet of a person, also while it waits. He has none then: the one
// before it does not come back.
func (l *Ledger) EndWallet(ctx context.Context, owner uuid.UUID, id int64, mailTo string) error {
	return l.wallet(ctx, owner, func(tx pgx.Tx, now Wallet) (*Refusal, error) {
		if now.ID == 0 || now.ID != id {
			var done bool
			err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT FROM payout_wallet_ended e JOIN payout_wallet w ON w.id = e.wallet_id
				                WHERE w.id = $1 AND w.owner_user_id = $2)`, id, owner).Scan(&done)
			if err != nil || done {
				return nil, err
			}
			return &Refusal{Code: NothingToUndo, Message: "this is not your wallet any more"}, nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO payout_wallet_ended (wallet_id) VALUES ($1)`, id); err != nil {
			return nil, err
		}
		return nil, writeTo(ctx, tx, mailTo, "ioGrid: your wallet was disconnected", fmt.Sprintf(
			"This wallet was disconnected from your account at ioGrid:\r\n\r\n%s\r\n\r\n"+
				"Nothing more is sent to it, and your account has no wallet now. What was on its way already still arrives.\r\n\r\n"+
				"If this was not you, sign in to ioGrid and change how you sign in: somebody else has used your account.\r\n",
			now.Address))
	})
}

// forgetAsks deletes what nobody needs any more.
func (l *Ledger) forgetAsks(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `DELETE FROM wallet_connect WHERE made_at < now() - interval '1 hour'`)
	return err
}
