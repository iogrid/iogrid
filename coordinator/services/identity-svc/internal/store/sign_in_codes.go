package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// The answers about a sign-in code, besides a fault of the database.
var (
	ErrTooManyCodes = errors.New("store: too many sign-in codes were asked for in the last hour")
	ErrCodeWrong    = errors.New("store: this is not the code")
	ErrCodeOld      = errors.New("store: there is no code here that is still good")
	ErrCodeTries    = errors.New("store: this code had too many wrong tries")
)

// CodeQuestion is somebody who asks for a sign-in code.
type CodeQuestion struct {
	Address string
	Mailbox string // the same for every spelling of the address
	Browser string // the hash of the secret in the browser's cookie
	Known   bool   // she has signed in there with this address before
}

// CodesAnHour are the limits of the questions. A code that signed somebody in counts
// only for MailboxAll and InAll: who signs in on many devices is no attacker. For a mailbox
// the questions of known browsers are counted apart from the others: somebody else who asks
// again and again keeps her out of her own browser no more.
type CodesAnHour struct {
	Mailbox    int // questions for one mailbox whose code was not used
	MailboxAll int // all questions for it
	InAll      int // codes that were made, for whomever
}

// CodeTries are the limits of the tries.
type CodeTries struct {
	GoodFor time.Duration // the age of a code
	Wrong   int           // wrong tries at one code
	ADay    int           // wrong tries for a mailbox in a day; after them each further code has one
}

// codesOfTheHour is one lock for all replicas: who counts the rows and then writes
// one does it alone.
const codesOfTheHour = 7_310_201

// CountCodeQuestion writes down that somebody asks, or says ErrTooManyCodes when the
// last hour has reached a limit. What it says does not depend on who the address
// belongs to.
func (s *Store) CountCodeQuestion(ctx context.Context, q CodeQuestion, most CodesAnHour) (id int64, err error) {
	err = s.countingCodes(ctx, q.Mailbox, q.Known, func(tx pgx.Tx, were CodesAnHour) error {
		if were.Mailbox >= most.Mailbox || were.MailboxAll >= most.MailboxAll || were.InAll >= most.InAll {
			return ErrTooManyCodes
		}
		return tx.QueryRow(ctx, `INSERT INTO sign_in_codes (address, mailbox, browser, known) VALUES ($1, $2, $3, $4) RETURNING id`,
			q.Address, q.Mailbox, q.Browser, q.Known).Scan(&id)
	})
	return id, err
}

// SetCode gives the question its code, unless inAll were made meanwhile.
func (s *Store) SetCode(ctx context.Context, id int64, codeHash string, inAll int) error {
	return s.countingCodes(ctx, "", false, func(tx pgx.Tx, were CodesAnHour) error {
		if were.InAll >= inAll {
			return ErrTooManyCodes
		}
		_, err := tx.Exec(ctx, `UPDATE sign_in_codes SET code_hash = $2 WHERE id = $1`, id, codeHash)
		return err
	})
}

// countingCodes calls then with what the last hour has for a mailbox, in known browsers or in others, and in all. Read
// committed, so that the counts are those after the lock.
func (s *Store) countingCodes(ctx context.Context, mailbox string, known bool, then func(tx pgx.Tx, were CodesAnHour) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, codesOfTheHour); err != nil {
			return err
		}
		var were CodesAnHour
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE mailbox = $1 AND known = $2 AND NOT used), count(*) FILTER (WHERE mailbox = $1 AND known = $2),
			count(*) FILTER (WHERE code_hash <> '')
			FROM sign_in_codes WHERE asked_at > now() - interval '1 hour'`, mailbox, known).Scan(&were.Mailbox, &were.MailboxAll, &were.InAll); err != nil {
			return err
		}
		return then(tx, were)
	})
}

// UseCode uses up the code of this browser for this address: nil once, when it is the
// right one. Only the newest question counts, and a wrong code is counted at it, also
// when no code was made: nobody can tell that from the answer.
func (s *Store) UseCode(ctx context.Context, address, browser, codeHash string, may CodeTries) error {
	answer := ErrCodeWrong
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var id int64
		var mailbox string
		var wrong int
		var used, right bool
		// FOR UPDATE: of two at the same moment the second sees what the first did.
		err := tx.QueryRow(ctx, `SELECT id, mailbox, tries, used, code_hash = $3 FROM sign_in_codes
			WHERE address = $1 AND browser = $2 AND asked_at > now() - make_interval(secs => $4)
			ORDER BY id DESC LIMIT 1 FOR UPDATE`, address, browser, codeHash, may.GoodFor.Seconds()).Scan(&id, &mailbox, &wrong, &used, &right)
		switch {
		case errors.Is(err, pgx.ErrNoRows), err == nil && used:
			answer = ErrCodeOld
			return nil
		case err != nil:
			return err
		}
		// The codes before this one only: what somebody tries at a later one takes no
		// try from her who has this one in her hand.
		var before int
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(tries), 0) FROM sign_in_codes
			WHERE mailbox = $1 AND id < $2 AND asked_at > now() - interval '1 day'`, mailbox, id).Scan(&before); err != nil {
			return err
		}
		most := may.Wrong
		if before >= may.ADay {
			most = 1
		}
		switch {
		case wrong >= most:
			answer = ErrCodeTries
			return nil
		case right:
			answer = nil
			_, err = tx.Exec(ctx, `UPDATE sign_in_codes SET used = TRUE WHERE id = $1`, id)
			return err
		case wrong+1 == most:
			answer = ErrCodeTries
		}
		_, err = tx.Exec(ctx, `UPDATE sign_in_codes SET tries = tries + 1 WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return err // nothing is written down, so nothing was used up
	}
	return answer
}

// WrongCodes are the wrong tries at the codes of the last day, and for how many mailboxes.
func (s *Store) WrongCodes(ctx context.Context) (wrong, mailboxes int, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT coalesce(sum(tries), 0), count(DISTINCT mailbox) FILTER (WHERE tries > 0)
		FROM sign_in_codes WHERE asked_at > now() - interval '1 day'`).Scan(&wrong, &mailboxes)
	return wrong, mailboxes, err
}

// PurgeSignInCodes deletes the questions that no limit counts any more: the wrong
// tries count for a day.
func (s *Store) PurgeSignInCodes(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM sign_in_codes WHERE asked_at < now() - interval '1 day'`)
	return tag.RowsAffected(), err
}
