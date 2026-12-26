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
}

// codesOfTheHour is one lock for all replicas: who counts the rows and then writes
// one does it alone.
const codesOfTheHour = 7_310_201

// CountCodeQuestion writes down that somebody asks, or says ErrTooManyCodes: when
// this mailbox was asked for as often as perMailbox in the last hour, or inAll codes
// were made in it. What it says does not depend on who the address belongs to.
func (s *Store) CountCodeQuestion(ctx context.Context, q CodeQuestion, perMailbox, inAll int) (id int64, err error) {
	err = s.countingCodes(ctx, q.Mailbox, func(tx pgx.Tx, ofMailbox, made int) error {
		if ofMailbox >= perMailbox || made >= inAll {
			return ErrTooManyCodes
		}
		return tx.QueryRow(ctx, `INSERT INTO sign_in_codes (address, mailbox, browser) VALUES ($1, $2, $3) RETURNING id`,
			q.Address, q.Mailbox, q.Browser).Scan(&id)
	})
	return id, err
}

// SetCode gives the question its code, unless inAll were made meanwhile.
func (s *Store) SetCode(ctx context.Context, id int64, codeHash string, inAll int) error {
	return s.countingCodes(ctx, "", func(tx pgx.Tx, _, made int) error {
		if made >= inAll {
			return ErrTooManyCodes
		}
		_, err := tx.Exec(ctx, `UPDATE sign_in_codes SET code_hash = $2 WHERE id = $1`, id, codeHash)
		return err
	})
}

// countingCodes calls then with the questions for a mailbox and the codes that were
// made, both in the last hour. Read committed, so that the counts are those after
// the lock.
func (s *Store) countingCodes(ctx context.Context, mailbox string, then func(tx pgx.Tx, ofMailbox, made int) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, codesOfTheHour); err != nil {
			return err
		}
		var ofMailbox, made int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE mailbox = $1), count(*) FILTER (WHERE code_hash <> '')
			FROM sign_in_codes WHERE asked_at > now() - interval '1 hour'`, mailbox).Scan(&ofMailbox, &made); err != nil {
			return err
		}
		return then(tx, ofMailbox, made)
	})
}

// UseCode uses up the code of this browser for this address: nil once, when it is the
// right one. Only the newest question counts, and a wrong code is counted at it, also
// when no code was made: nobody can tell that from the answer.
func (s *Store) UseCode(ctx context.Context, address, browser, codeHash string, goodFor time.Duration, most int) error {
	answer := ErrCodeWrong
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var id int64
		var wrong int
		var used, right bool
		// FOR UPDATE: of two at the same moment the second sees what the first did.
		err := tx.QueryRow(ctx, `SELECT id, tries, used, code_hash = $3 FROM sign_in_codes
			WHERE address = $1 AND browser = $2 AND asked_at > now() - make_interval(secs => $4)
			ORDER BY id DESC LIMIT 1 FOR UPDATE`, address, browser, codeHash, goodFor.Seconds()).Scan(&id, &wrong, &used, &right)
		switch {
		case errors.Is(err, pgx.ErrNoRows), err == nil && used:
			answer = ErrCodeOld
			return nil
		case err != nil:
			return err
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

// PurgeSignInCodes deletes the questions that no limit counts any more.
func (s *Store) PurgeSignInCodes(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM sign_in_codes WHERE asked_at < now() - interval '1 hour'`)
	return tag.RowsAffected(), err
}
