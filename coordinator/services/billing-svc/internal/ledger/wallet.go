package ledger

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

// Wallet is where the earnings of an owner go. Nothing is paid before UsableAt.
type Wallet struct {
	ID              int64
	Address         string
	SetAt, UsableAt time.Time
	Usable          bool
	Before          string // while it waits: the wallet that UndoWallet brings back, if there is one
	Ping            bool   // it was connected with Ping
}

// Ask is the text that a wallet has to sign, until Until.
type Ask struct {
	Number, Text string
	Until        time.Time
}

// askFor is how long a number is good.
const askFor = 5 * time.Minute

// AskWallet makes the number with which an owner proves that a wallet is his. Only the
// last number of an owner is good.
func (l *Ledger) AskWallet(ctx context.Context, owner uuid.UUID, wallet string) (Ask, error) {
	if _, err := payoutwallet.Address(wallet); err != nil {
		return Ask{}, badWallet(err)
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never fails
	a := Ask{Number: hex.EncodeToString(raw)}
	a.Text = payoutwallet.Text(l.limits.Site, owner, wallet, Network, a.Number)
	err := l.pool.QueryRow(ctx, `
		INSERT INTO payout_wallet_ask (owner_user_id, wallet, number) VALUES ($1, $2, $3)
		    ON CONFLICT (owner_user_id) DO UPDATE SET wallet = $2, number = $3, made_at = now()
		RETURNING made_at`, owner, wallet, a.Number).Scan(&a.Until)
	a.Until = a.Until.Add(askFor)
	return a, err
}

// SetWallet makes a wallet that has signed its Ask the one of an owner, and writes to him
// at mailTo when that is not empty. The same call again changes nothing.
func (l *Ledger) SetWallet(ctx context.Context, owner uuid.UUID, wallet, number, signature, mailTo string) error {
	if err := payoutwallet.Check(l.limits.Site, owner, wallet, Network, number, signature); err != nil {
		return badWallet(err)
	}
	return l.wallet(ctx, owner, func(tx pgx.Tx, now Wallet) (*Refusal, error) {
		asked, err := tx.Exec(ctx, `
			DELETE FROM payout_wallet_ask
			 WHERE owner_user_id = $1 AND wallet = $2 AND number = $3 AND made_at > now() - $4::interval`,
			owner, wallet, number, askFor)
		if err != nil {
			return nil, err
		}
		if asked.RowsAffected() == 0 {
			if now.Address == wallet {
				return nil, nil // the same call again, also after he has chosen something else
			}
			return &Refusal{Code: NumberExpired, Message: "this text is no longer good. Sign a new one"}, nil
		}
		return l.put(ctx, tx, now, owner, wallet, number, signature, "", mailTo)
	})
}

// put makes a wallet that has proven itself the one of an owner, and writes to him. The lock of
// his wallet is held. A Ping wallet comes with the message that it has signed. Without one the wallet
// has signed the text of the ledger, that the earnings are to be paid to it: that is his choice too.
func (l *Ledger) put(ctx context.Context, tx pgx.Tx, now Wallet, owner uuid.UUID, wallet, number, signature, message, mailTo string) (*Refusal, error) {
	if now.Address == wallet { // it keeps the wait that it has stood
		if message == "" {
			return nil, choose(ctx, tx, owner, ToWallet)
		}
		return nil, nil
	}
	var of uuid.UUID
	if _, err := tx.Exec(ctx,
		`INSERT INTO payout_wallet_of (wallet, owner_user_id) VALUES ($1, $2) ON CONFLICT (wallet) DO NOTHING`, wallet, owner); err != nil {
		return nil, err
	}
	if err := tx.QueryRow(ctx, `SELECT owner_user_id FROM payout_wallet_of WHERE wallet = $1`, wallet).Scan(&of); err != nil {
		return nil, err
	}
	if of != owner {
		return &Refusal{Code: WalletTaken, Message: "this wallet belongs to another account. Take another wallet"}, nil
	}
	if now.ID != 0 && !now.Usable {
		if err := undo(ctx, tx, now.ID, "followed"); err != nil {
			return nil, err
		}
	}
	var id int64
	var usable time.Time
	if err := tx.QueryRow(ctx, `
			INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, usable_at)
			VALUES ($1, $2, $3, $4, $5, now() + $6::interval) RETURNING id, usable_at`,
		owner, wallet, Network, number, signature, l.limits.WalletWait).Scan(&id, &usable); err != nil {
		return nil, err
	}
	if message != "" {
		sends, err := sendsToWallet(ctx, tx, owner)
		if err != nil {
			return nil, err
		}
		then := "What you earn at ioGrid stays in your balance there until you send it to a wallet."
		if sends {
			then = "From then on what you earn at ioGrid goes to it."
		}
		if _, err := tx.Exec(ctx, `INSERT INTO payout_wallet_message (wallet_id, message) VALUES ($1, $2)`, id, message); err != nil {
			return nil, err
		}
		return nil, writeTo(ctx, tx, mailTo, "ioGrid: your Ping wallet is connected", fmt.Sprintf(
			"This Ping wallet was connected to your account at ioGrid:\r\n\r\n%s\r\n\r\n"+
				"Nothing is sent to it until %s. %s Nothing can be taken from it.\r\n\r\n"+
				"If this was not you, sign in to ioGrid, open the page Wallet and press Disconnect before that time. "+
				"Then change how you sign in: somebody else has used your account.\r\n",
			wallet, usable.UTC().Format("2 January 2006, 15:04 UTC"), then))
	}
	if err := choose(ctx, tx, owner, ToWallet); err != nil {
		return nil, err
	}
	return nil, writeTo(ctx, tx, mailTo, "ioGrid: a new wallet for your earnings", fmt.Sprintf(
		"Your account at ioGrid has a new wallet for its earnings:\r\n\r\n%s\r\n\r\n"+
			"Nothing is paid to it until %s. From then on your earnings go to this wallet.\r\n\r\n"+
			"If this was not you, sign in to ioGrid, open the page Earnings and press Undo or Disconnect before that time. "+
			"Then change how you sign in: somebody else has used your account.\r\n",
		wallet, usable.UTC().Format("2 January 2006, 15:04 UTC")))
}

// UndoWallet takes back a wallet that still waits. The one before it counts again at once.
func (l *Ledger) UndoWallet(ctx context.Context, owner uuid.UUID, id int64, mailTo string) error {
	return l.wallet(ctx, owner, func(tx pgx.Tx, now Wallet) (*Refusal, error) {
		if now.ID != id {
			var done bool
			err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT FROM payout_wallet_undone u JOIN payout_wallet w ON w.id = u.wallet_id
				                WHERE w.id = $1 AND w.owner_user_id = $2)`, id, owner).Scan(&done)
			if err != nil || done {
				return nil, err
			}
		}
		if now.ID != id || now.Usable {
			return &Refusal{Code: NothingToUndo, Message: "this wallet no longer waits, so it cannot be undone. Set another one"}, nil
		}
		if err := undo(ctx, tx, id, "undone"); err != nil {
			return nil, err
		}
		sends, err := sendsToWallet(ctx, tx, owner)
		if err != nil {
			return nil, err
		}
		to := "Your account has no wallet now. What you earn stays in your balance at ioGrid."
		switch {
		case now.Before != "" && sends:
			to = "Your earnings go to the wallet before it again:\r\n\r\n" + now.Before
		case now.Before != "":
			to = "The wallet before it counts again:\r\n\r\n" + now.Before
		}
		return nil, writeTo(ctx, tx, mailTo, "ioGrid: the new wallet for your earnings was undone", fmt.Sprintf(
			"This wallet was taken off your account at ioGrid:\r\n\r\n%s\r\n\r\n%s\r\n\r\n"+
				"If this was not you, sign in to ioGrid and change how you sign in: somebody else has used your account.\r\n",
			now.Address, to))
	})
}

// WalletOf returns the wallet of an owner. Its ID is 0 when he has none.
func (l *Ledger) WalletOf(ctx context.Context, owner uuid.UUID) (Wallet, error) {
	return walletOf(ctx, l.pool, owner)
}

func walletOf(ctx context.Context, db querier, owner uuid.UUID) (w Wallet, err error) {
	err = db.QueryRow(ctx, `
		SELECT n.id, n.wallet, n.set_at, n.usable_at, n.usable, n.message <> '', coalesce((
		       SELECT CASE WHEN NOT EXISTS (SELECT FROM payout_wallet_ended e WHERE e.wallet_id = b.id) THEN b.wallet END
		         FROM payout_wallet b
		        WHERE b.owner_user_id = n.owner_user_id AND b.network = n.network AND b.id < n.id AND NOT n.usable
		          AND NOT EXISTS (SELECT FROM payout_wallet_undone u WHERE u.wallet_id = b.id)
		        ORDER BY b.id DESC LIMIT 1), '')
		  FROM payout_wallet_now n WHERE n.owner_user_id = $1 AND n.network = $2`, owner, Network).
		Scan(&w.ID, &w.Address, &w.SetAt, &w.UsableAt, &w.Usable, &w.Ping, &w.Before)
	if errors.Is(err, pgx.ErrNoRows) {
		return Wallet{}, nil
	}
	return w, err
}

// wallet runs one change of the wallet of an owner, and gives it the one he has now. The
// changes of one owner, and what is approved to be paid to him, come one after another.
func (l *Ledger) wallet(ctx context.Context, owner uuid.UUID, fn func(tx pgx.Tx, now Wallet) (*Refusal, error)) error {
	var no *Refusal
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockWallet(ctx, tx, owner); err != nil {
			return err
		}
		now, err := walletOf(ctx, tx, owner)
		if err != nil {
			return err
		}
		no, err = fn(tx, now)
		return err
	})
	if err == nil && no != nil {
		return no
	}
	return err
}

func lockWallet(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('payout_wallet:' || $1::text, 0))`, owner)
	return err
}

func undo(ctx context.Context, tx pgx.Tx, id int64, why string) error {
	_, err := tx.Exec(ctx, `INSERT INTO payout_wallet_undone (wallet_id, why) VALUES ($1, $2)`, id, why)
	return err
}

func writeTo(ctx context.Context, tx pgx.Tx, address, subject, text string) error {
	if address == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO payout_wallet_mail (address, subject, text) VALUES ($1, $2, $3)`, address, subject, text)
	return err
}

func badWallet(err error) error {
	if errors.Is(err, payoutwallet.ErrNoWallet) {
		return &Refusal{Code: BadWallet, Message: err.Error()}
	}
	return &Refusal{Code: BadSignature, Message: err.Error()}
}

// MailTo sends one text to one address.
type MailTo func(ctx context.Context, to, subject, text string) error

// mailOwners sends what is due, each mail alone. A nil mail sends none. After a day an
// alarm tells the operators that an owner does not know of a change; after a week the
// text goes, and his address with it.
func (l *Ledger) mailOwners(ctx context.Context, mail MailTo) error {
	if _, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'owner_not_mailed', id::text, 'A mail to the owner of a Mac about his wallet has not left for a day (' || subject || '). Look at the mail server.'
		  FROM payout_wallet_mail WHERE made_at < now() - interval '1 day'
		    ON CONFLICT (kind, reference) DO NOTHING`); err != nil {
		return err
	}
	if _, err := l.pool.Exec(ctx, `DELETE FROM payout_wallet_mail WHERE made_at < now() - interval '7 days'`); err != nil {
		return err
	}
	for mail != nil {
		var id int64
		var to, subject, text string
		err := l.pool.QueryRow(ctx, `
			UPDATE payout_wallet_mail
			   SET tries = tries + 1, next_at = now() + least(60, 1 << least(tries, 6)) * interval '1 minute'
			 WHERE id = (SELECT id FROM payout_wallet_mail WHERE next_at <= now()
			              ORDER BY next_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id, address, subject, text`).Scan(&id, &to, &subject, &text)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := mail(ctx, to, subject, text); err != nil {
			return fmt.Errorf("mail %d: %w", id, err)
		}
		if _, err := l.pool.Exec(ctx, `DELETE FROM payout_wallet_mail WHERE id = $1`, id); err != nil {
			return err
		}
	}
	return nil
}
