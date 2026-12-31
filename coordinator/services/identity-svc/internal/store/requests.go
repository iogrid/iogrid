package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// What somebody can ask us about their data.
const (
	WantsSee   = "see"
	WantsErase = "erase"
)

// How a request ends. Nobody writes Erased by hand: it is there when it has happened.
const (
	Answered  = "answered"
	Erased    = "erased"
	Refused   = "refused"
	Withdrawn = "withdrawn"
)

// The other steps of a request. The end of one is a step as well, with the word above.
const (
	stepCame  = "came"
	StepFile  = "file"  // the file with their data was made
	stepSet   = "set"   // the account is set to be deleted, in seven days
	stepKept  = "kept"  // one of us has taken that back, and the request is open again
	stepBegun = "begun" // the deleting has begun and cannot be taken back
)

// The answers about a request, besides a fault of the database.
var (
	ErrRequestOpen  = errors.New("identity-svc: such a request of this person is open already")
	ErrRequestEnded = errors.New("identity-svc: the request has ended")
	ErrRequestRuns  = errors.New("identity-svc: the account is about to be deleted, and only that ends the request")
	ErrNoFile       = errors.New("identity-svc: nobody has made the file")
)

// Request is one of them, from its arrival to its end.
type Request struct {
	ID     uuid.UUID `json:"id"`
	UserID uuid.UUID `json:"user"`
	Mail   *string   `json:"mail"` // nil: the person is erased
	Wants  string    `json:"wants"`
	// State is open, set (the account is deleted at DeletedAt), erasing, or how it ended.
	State     string     `json:"state"`
	ArrivedOn string     `json:"arrived_on"`
	DueOn     string     `json:"due_on"`
	NotedAt   time.Time  `json:"noted_at"`
	EndedAt   *time.Time `json:"ended_at"`
	DeletedAt *time.Time `json:"deleted_at"`
	Held      string     `json:"held"` // what stood in the way on that day, one word
	Files     int        `json:"files"`
	Steps     []Step     `json:"steps" db:"-"`
}

// Step is what was done about it. Who is the address of the one who did it, nil when it was the person or nobody.
type Step struct {
	At   time.Time `json:"at"`
	Who  *string   `json:"who"`
	What string    `json:"what"`
	Note string    `json:"note"`
}

const requestColumns = `r.id, r.user_id, (SELECT u.primary_email::text FROM users u WHERE u.id = r.user_id AND u.deleted_at IS NULL), r.wants,
	CASE WHEN r.ended_how IS NOT NULL THEN r.ended_how WHEN r.wants = 'see' OR l.user_id IS NULL THEN 'open' WHEN l.begun_at IS NULL THEN 'set' ELSE 'erasing' END,
	to_char(r.arrived_on, 'YYYY-MM-DD'), to_char(r.due_on, 'YYYY-MM-DD'), r.noted_at, r.ended_at,
	CASE WHEN r.ended_at IS NULL AND r.wants = 'erase' THEN l.ends_at END, CASE WHEN r.ended_at IS NULL AND r.wants = 'erase' THEN coalesce(l.held, '') ELSE '' END,
	(SELECT count(*) FROM data_request_steps s WHERE s.request_id = r.id AND s.what = 'file')
	FROM data_requests r LEFT JOIN leavings l ON l.user_id = r.user_id `

// Requests are the open ones, the one that is due first on top, and then the newest that have ended.
func (s *Store) Requests(ctx context.Context, most int) ([]Request, error) {
	return s.requests(ctx, `ORDER BY r.ended_at IS NOT NULL, CASE WHEN r.ended_at IS NULL THEN r.due_on END, r.ended_at DESC, r.id LIMIT $1`, most)
}

// RequestsOf are all of one person with their steps, the newest on top.
func (s *Store) RequestsOf(ctx context.Context, user uuid.UUID) ([]Request, error) {
	all, err := s.requests(ctx, `WHERE r.user_id = $1 ORDER BY r.noted_at DESC, r.id`, user)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Steps, err = s.stepsOf(ctx, all[i].ID); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// RequestOf is one with its steps. ErrNotFound: there is none.
func (s *Store) RequestOf(ctx context.Context, id uuid.UUID) (*Request, error) {
	all, err := s.requests(ctx, `WHERE r.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, ErrNotFound
	}
	all[0].Steps, err = s.stepsOf(ctx, id)
	return &all[0], err
}

func (s *Store) requests(ctx context.Context, which string, args ...any) ([]Request, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+requestColumns+which, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Request])
}

func (s *Store) stepsOf(ctx context.Context, request uuid.UUID) ([]Step, error) {
	rows, err := s.Pool.Query(ctx, `SELECT s.at, (SELECT u.primary_email::text FROM users u WHERE u.id = s.by), s.what, s.note
		FROM data_request_steps s WHERE s.request_id = $1 ORDER BY s.id`, request)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]Step{}, rows, pgx.RowToStructByPos[Step])
}

// Ask writes down that a person has asked. arrived is the day on which it came to us, and note how we know that it is
// them. ErrRequestOpen: the same is open already.
func (s *Store) Ask(ctx context.Context, user uuid.UUID, wants string, arrived time.Time, by uuid.UUID, note string) (id uuid.UUID, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := holdUser(ctx, tx, user); err != nil {
			return err
		}
		if id, err = openRequest(ctx, tx, user, wants); err != nil {
			return err
		}
		if id != uuid.Nil {
			return ErrRequestOpen
		}
		id, err = newRequest(ctx, tx, user, wants, arrived, &by, note)
		return err
	})
	return id, err
}

func newRequest(ctx context.Context, tx pgx.Tx, user uuid.UUID, wants string, arrived time.Time, by *uuid.UUID, note string) (id uuid.UUID, err error) {
	if err := tx.QueryRow(ctx, `INSERT INTO data_requests (user_id, wants, arrived_on, due_on)
		VALUES ($1, $2, $3::date, ($3::date + interval '1 month')::date) RETURNING id`, user, wants, arrived.Format(time.DateOnly)).Scan(&id); err != nil {
		return id, err
	}
	return id, addStep(ctx, tx, id, by, stepCame, note)
}

// openRequest is the one that is open, or uuid.Nil.
func openRequest(ctx context.Context, tx pgx.Tx, user uuid.UUID, wants string) (id uuid.UUID, err error) {
	err = tx.QueryRow(ctx, `SELECT id FROM data_requests WHERE user_id = $1 AND wants = $2 AND ended_at IS NULL FOR UPDATE`, user, wants).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

func addStep(ctx context.Context, tx pgx.Tx, request uuid.UUID, by *uuid.UUID, what, note string) error {
	_, err := tx.Exec(ctx, `INSERT INTO data_request_steps (request_id, by, what, note) VALUES ($1, $2, $3, $4)`, request, by, what, note)
	return err
}

func endRequest(ctx context.Context, tx pgx.Tx, request uuid.UUID, by *uuid.UUID, how, note string) error {
	if _, err := tx.Exec(ctx, `UPDATE data_requests SET ended_at = now(), ended_how = $2 WHERE id = $1`, request, how); err != nil {
		return err
	}
	return addStep(ctx, tx, request, by, how, note)
}

// noteSet writes down that the account is set to be deleted. Whoever does it alone on the website has asked today.
func noteSet(ctx context.Context, tx pgx.Tx, user uuid.UUID, by *uuid.UUID) error {
	id, err := openRequest(ctx, tx, user, WantsErase)
	if err == nil && id == uuid.Nil {
		id, err = newRequest(ctx, tx, user, WantsErase, time.Now().UTC(), by, "")
	}
	if err != nil {
		return err
	}
	return addStep(ctx, tx, id, by, stepSet, "")
}

// endOpen ends what is open of a person, by nobody's hand.
func endOpen(ctx context.Context, tx pgx.Tx, user uuid.UUID, how string, wants ...string) error {
	for _, w := range wants {
		id, err := openRequest(ctx, tx, user, w)
		if err != nil {
			return err
		}
		if id == uuid.Nil {
			continue
		}
		if err := endRequest(ctx, tx, id, nil, how, ""); err != nil {
			return err
		}
	}
	return nil
}

// holdRequest holds one that is still open.
func holdRequest(ctx context.Context, tx pgx.Tx, id uuid.UUID) (user uuid.UUID, wants string, err error) {
	var over bool
	err = tx.QueryRow(ctx, `SELECT user_id, wants, ended_at IS NOT NULL FROM data_requests WHERE id = $1 FOR UPDATE`, id).Scan(&user, &wants, &over)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return user, wants, ErrNotFound
	case err == nil && over:
		return user, wants, ErrRequestEnded
	}
	return user, wants, err
}

// FileMade writes down that somebody has made the file with the data of the person.
func (s *Store) FileMade(ctx context.Context, request, by uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, _, err := holdRequest(ctx, tx, request); err != nil {
			return err
		}
		return addStep(ctx, tx, request, &by, StepFile, "")
	})
}

// EndRequest ends it by hand: Answered, Refused or Withdrawn. An account that is about to be deleted ends its request
// by itself, or its owner does by keeping it, or one of us takes it back first (KeepFor).
func (s *Store) EndRequest(ctx context.Context, request, by uuid.UUID, how, note string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		user, wants, err := holdRequest(ctx, tx, request)
		if err != nil {
			return err
		}
		if wants == WantsErase {
			if l, err := leavingOf(ctx, tx, user); err != nil {
				return err
			} else if l != nil {
				return ErrRequestRuns
			}
		}
		if how == Answered {
			var file bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM data_request_steps WHERE request_id = $1 AND what = $2)`, request, StepFile).Scan(&file); err != nil {
				return err
			}
			if !file {
				return ErrNoFile
			}
		}
		return endRequest(ctx, tx, request, &by, how, note)
	})
}

// PersonOf is what the services know somebody by: the id, the workspaces that they own, and the addresses that they
// have proven. Once the person is erased there are no addresses.
func (s *Store) PersonOf(ctx context.Context, user uuid.UUID) (kept.Person, error) {
	of := kept.Person{ID: user, Workspaces: []uuid.UUID{}}
	own, err := ownWorkspaces(ctx, s.Pool, user)
	if err != nil {
		return of, err
	}
	for _, w := range own {
		of.Workspaces = append(of.Workspaces, w.ID)
	}
	of.Mails, err = provenBy(ctx, s.Pool, user)
	return of, err
}

func provenBy(ctx context.Context, q Querier, user uuid.UUID) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT email::text FROM identifiers WHERE user_id = $1 AND verified AND email <> '' ORDER BY 1`, user)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]string{}, rows, pgx.RowTo[string])
}
