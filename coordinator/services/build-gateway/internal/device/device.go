// Package device gives a program on somebody's own computer a key of their workspace without a key that anybody
// types: the device authorization grant of RFC 8628 (docs/adr/0023, docs/contracts/device-v1.md). The program
// asks and shows a code. The person opens our page, sees the same code there, and says yes for one of their
// workspaces, or no. The program asks until it has the key.
//
// The key is made when the program comes for it, and stands in that one answer. Nothing here keeps it, and of
// the program's own code the table has a hash.
package device

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Keys makes a key of a workspace. The key is worth what scope says and nothing else, has name on the list of
// the workspace, and ends when userID leaves the workspace. An error means that nobody has a key of it; one that is
// ErrNo, that this person may give none away any more; one that is ErrMaybe, that a second try could leave a second key.
type Keys interface {
	Mint(ctx context.Context, workspaceID, userID, name, scope string) (key string, err error)
}

const (
	lasts = 10 * time.Minute // from the question to the key
	pause = 5 * time.Second  // between two questions of a program, and what each hurry adds to it
	early = time.Second      // a question that comes so much before its time was not in a hurry: the way takes its time

	// within is how long a key may take, and what is written down after it.
	within = 10 * time.Second
	// kept is how long a question stays when its time is over: a program that asks late hears that it is late.
	kept = time.Hour
	// mostOpen is how many questions of everybody wait for an answer at once. Somebody who guesses a code of
	// eight letters would have to hit one of them among 25,600,000,000.
	mostOpen = 5000
)

// Programs is what the customers' programs say about a key for them.
type Programs struct {
	// May says whether the programs of this workspace are taken.
	May func(workspaceID string) bool
	// GridADay is what all programs of a workspace may cost in a day, "500".
	GridADay string
}

const forPrograms = "programs"

// The answers to a program that has no key (yet), in the words of RFC 8628 and RFC 6749.
var (
	ErrPending = refusal("authorization_pending")
	ErrHurry   = refusal("slow_down")
	ErrNo      = refusal("access_denied")
	ErrLate    = refusal("expired_token")
	ErrGrant   = refusal("invalid_grant") // no such code, or its key was handed out already
	ErrScope   = refusal("invalid_scope")
	ErrRequest = refusal("invalid_request")
)

type refusal string

func (r refusal) Error() string { return "device: " + string(r) }

var (
	// ErrCode is for the person: nobody waits with this code.
	ErrCode = errors.New("device: nobody waits with this code")
	// ErrOff is for the person too: no programs are taken from this workspace, so a key for them would be good for nothing.
	ErrOff = errors.New("device: no programs from this workspace")
	// ErrMaybe: a key may have been made whose text is lost.
	ErrMaybe = errors.New("device: there may be a key already")
	// ErrFull: too many questions are open.
	ErrFull = errors.New("device: too many questions are open")
)

// Asked is what a program gets for its question.
type Asked struct {
	Device string // the program's own code, which gets it the key
	Code   string // what the person sees at both places, "WDJB-MJHT"
}

// Ask is a question as the person sees it.
type Ask struct {
	// Name is what the program calls itself. Anybody can call a program anything.
	Name  string    `json:"name"`
	Scope string    `json:"scope"`
	Code  string    `json:"code"`
	Until time.Time `json:"until"`
	// GridADay is what the programs of a workspace may cost in a day. Only with the scope programs.
	GridADay string `json:"grid_a_day,omitempty"`
}

// Answer is what a person says to a question.
type Answer struct {
	Yes                 bool
	WorkspaceID, UserID string // only with a yes
}

// Service answers the questions.
type Service struct {
	tables   *Tables
	keys     Keys
	programs *Programs
	logger   *slog.Logger
	now      func() time.Time
}

// New needs all but programs: without them nobody gets a key for programs.
func New(tables *Tables, keys Keys, programs *Programs, logger *slog.Logger) *Service {
	return &Service{tables: tables, keys: keys, programs: programs, logger: logger, now: time.Now}
}

// scopes are what a key can be for, and a question has exactly one.
func (s *Service) scopes() []string {
	if s.programs == nil {
		return []string{"ai"}
	}
	return []string{"ai", forPrograms}
}

var (
	clientForm = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	// A name goes onto our page and onto the list of keys: letters and digits of any script, and what stands in a name.
	nameForm = regexp.MustCompile(`^[\p{L}\p{N}](?:[\p{L}\p{N}\p{M} ._'()-]{0,38}[\p{L}\p{N}\p{M}.)])?$`)
)

// Ask begins: a program wants a key.
func (s *Service) Ask(ctx context.Context, client, name, scope string) (Asked, error) {
	if !clientForm.MatchString(client) || !nameForm.MatchString(name) {
		return Asked{}, ErrRequest
	}
	if !slices.Contains(s.scopes(), scope) {
		return Asked{}, ErrScope
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // it never fails
	device := base64.RawURLEncoding.EncodeToString(secret)
	for range 5 { // two open questions never have the same code
		code := newCode()
		switch err := s.tables.add(ctx, hash(device), code, client, name, scope, s.now()); {
		case errors.Is(err, errTaken):
			continue
		case err != nil:
			return Asked{}, err
		}
		return Asked{Device: device, Code: shown(code)}, nil
	}
	return Asked{}, errors.New("device: no free code")
}

// Token is the key for the program that has this code of its own, or why there is none.
func (s *Service) Token(ctx context.Context, client, device string) (string, error) {
	mine := hash(device)
	yes, err := s.tables.take(ctx, mine, client, s.now())
	if err != nil {
		return "", err
	}
	// From here on nobody else gets this far with the code. A program that goes away in the middle does not
	// leave a key behind that is half made.
	ctx = context.WithoutCancel(ctx)
	soon, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	key, err := s.keys.Mint(soon, yes.workspace, yes.user, yes.name, yes.scope)
	if err == nil && key == "" {
		err = errors.New("it is empty")
	}
	next := done
	switch {
	case errors.Is(err, ErrNo):
		next = refused
	case errors.Is(err, ErrMaybe):
		// One yes is for one key. The program begins again, and so does the person.
		s.logger.ErrorContext(ctx, "a yes is used up without a key", slog.String("error", err.Error()))
		next, err = lost, ErrLate
	case err != nil:
		next = allowed // the person has said yes, so the program may come for it again
	}
	soon, cancel = context.WithTimeout(ctx, within)
	defer cancel()
	marked := s.tables.made(soon, mine, next)
	switch {
	case next == allowed:
		return "", errors.Join(fmt.Errorf("device: make the key: %w", err), marked)
	case marked != nil:
		// It stays at "making", and gets no second key all the same.
		s.logger.WarnContext(ctx, "the end of a question is not written down", slog.String("error", marked.Error()))
	}
	if said, ok := errors.AsType[refusal](err); ok {
		return "", said
	}
	return key, nil
}

// Look finds the question that waits with a code, however somebody has typed it.
func (s *Service) Look(ctx context.Context, code string) (Ask, error) {
	plain, ok := plainCode(code)
	if !ok {
		return Ask{}, ErrCode
	}
	ask, err := s.tables.look(ctx, plain, s.now())
	if err == nil && ask.Scope == forPrograms && s.programs != nil {
		ask.GridADay = s.programs.GridADay
	}
	return ask, err
}

// Say answers it, once.
func (s *Service) Say(ctx context.Context, code string, a Answer) error {
	plain, ok := plainCode(code)
	if !ok {
		return ErrCode
	}
	if a.Yes && (a.WorkspaceID == "" || a.UserID == "") {
		return errors.New("device: a yes without a workspace or a person")
	}
	if a.Yes {
		ask, err := s.tables.look(ctx, plain, s.now())
		if err != nil {
			return err
		}
		if ask.Scope == forPrograms && (s.programs == nil || !s.programs.May(a.WorkspaceID)) {
			return ErrOff
		}
	}
	return s.tables.say(ctx, plain, a, s.now())
}

// letters are those of RFC 8628, section 6.1: no vowels, so that no code is a word, and nothing that looks like
// something else.
const letters = "BCDFGHJKLMNPQRSTVWXZ"

const codeLength = 8

func newCode() string {
	code := make([]byte, 0, codeLength)
	for len(code) < codeLength {
		var b [16]byte
		_, _ = rand.Read(b[:])
		for _, v := range b {
			// 240 is the last multiple of 20 in a byte: every letter is as likely as the others.
			if v < 240 && len(code) < codeLength {
				code = append(code, letters[int(v)%len(letters)])
			}
		}
	}
	return string(code)
}

func shown(code string) string { return code[:codeLength/2] + "-" + code[codeLength/2:] }

// plainCode takes "wdjb mjht" for "WDJBMJHT".
func plainCode(typed string) (string, bool) {
	if len(typed) > 40 {
		return "", false
	}
	code := strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(typed))
	return code, len(code) == codeLength && strings.Trim(code, letters) == ""
}

func hash(device string) []byte {
	sum := sha256.Sum256([]byte(device))
	return sum[:]
}

// The states of a question.
const (
	waiting = "waiting" // for the person
	allowed = "allowed" // the program may come for its key
	making  = "making"  // it came, and the key is being made
	done    = "done"    // it has it
	refused = "refused"
	lost    = "lost" // there may be a key, and nobody has it
)

// Tables are the questions in the database.
type Tables struct{ pool *pgxpool.Pool }

// NewTables needs EnsureSchema before anything else.
func NewTables(pool *pgxpool.Pool) *Tables { return &Tables{pool: pool} }

// EnsureSchema makes the table. Every pod may call it at any time. A new column comes with its own ALTER TABLE ...
// ADD COLUMN IF NOT EXISTS below, never by a change up here.
func (t *Tables) EnsureSchema(ctx context.Context) error {
	if _, err := t.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_asks (
    code_hash    BYTEA PRIMARY KEY,         -- SHA-256 of the program's own code
    user_code    TEXT NOT NULL UNIQUE,      -- what the person sees
    client       TEXT NOT NULL,
    name         TEXT NOT NULL,             -- what the program calls itself
    scope        TEXT NOT NULL,
    state        TEXT NOT NULL,
    workspace_id TEXT NOT NULL DEFAULT '',  -- from a yes on
    user_id      TEXT NOT NULL DEFAULT '',
    ends_at      TIMESTAMPTZ NOT NULL,
    asked_at     TIMESTAMPTZ,               -- when the program came last
    pause_s      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS build_gateway_asks_end ON build_gateway_asks (ends_at);`); err != nil {
		return fmt.Errorf("device: ensure schema: %w", err)
	}
	return nil
}

// errTaken: another question has this code.
var errTaken = errors.New("device: the code is taken")

func (t *Tables) add(ctx context.Context, mine []byte, code, client, name, scope string, now time.Time) error {
	made, err := t.pool.Exec(ctx, `
INSERT INTO build_gateway_asks (code_hash, user_code, client, name, scope, state, ends_at, pause_s)
SELECT $1, $2, $3, $4, $5, $6, $7, $8
 WHERE (SELECT count(*) FROM build_gateway_asks WHERE ends_at > $9) < $10`,
		mine, code, client, name, scope, waiting, now.Add(lasts), int(pause/time.Second), now, mostOpen)
	if is, ok := errors.AsType[*pgconn.PgError](err); ok && is.Code == "23505" {
		return errTaken
	}
	if err != nil {
		return fmt.Errorf("device: write a question down: %w", err)
	}
	if made.RowsAffected() == 0 {
		return ErrFull
	}
	return nil
}

// granted is a yes whose key is to be made.
type granted struct{ workspace, user, name, scope string }

// take finds out what a program hears. Without an error the key is to be made now, by the caller and by nobody else:
// the row is locked while we look, and from then on the state says it.
func (t *Tables) take(ctx context.Context, mine []byte, client string, now time.Time) (granted, error) {
	var yes granted
	var answer error
	err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		var by, state string
		var ends time.Time
		var last *time.Time
		var seconds int
		err := tx.QueryRow(ctx, `
SELECT client, state, ends_at, asked_at, pause_s, workspace_id, user_id, name, scope
  FROM build_gateway_asks WHERE code_hash = $1 FOR UPDATE`, mine).
			Scan(&by, &state, &ends, &last, &seconds, &yes.workspace, &yes.user, &yes.name, &yes.scope)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || err == nil && (by != client || state == done):
			answer = ErrGrant
			return nil
		case err != nil:
			return err
		case state == refused:
			answer = ErrNo
			return nil
		case state == lost || !now.Before(ends):
			answer = ErrLate
			return nil
		case last != nil && now.Before(last.Add(time.Duration(seconds)*time.Second-early)):
			answer = ErrHurry
			seconds += int(pause / time.Second)
		case state == allowed:
			state = making
		default:
			answer = ErrPending
		}
		_, err = tx.Exec(ctx, `UPDATE build_gateway_asks SET state = $2, asked_at = $3, pause_s = $4 WHERE code_hash = $1`, mine, state, now, seconds)
		return err
	})
	if err != nil {
		return granted{}, fmt.Errorf("device: look for a code: %w", err)
	}
	return yes, answer
}

// made ends what take has begun.
func (t *Tables) made(ctx context.Context, mine []byte, next string) error {
	if _, err := t.pool.Exec(ctx, `UPDATE build_gateway_asks SET state = $3 WHERE code_hash = $1 AND state = $2`, mine, making, next); err != nil {
		return fmt.Errorf("device: a question is %s: %w", next, err)
	}
	return nil
}

func (t *Tables) look(ctx context.Context, code string, now time.Time) (Ask, error) {
	a := Ask{Code: shown(code)}
	err := t.pool.QueryRow(ctx, `SELECT name, scope, ends_at FROM build_gateway_asks WHERE user_code = $1 AND state = $2 AND ends_at > $3`,
		code, waiting, now).Scan(&a.Name, &a.Scope, &a.Until)
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, ErrCode
	}
	if err != nil {
		return Ask{}, fmt.Errorf("device: look for a question: %w", err)
	}
	return a, nil
}

func (t *Tables) say(ctx context.Context, code string, a Answer, now time.Time) error {
	state := refused
	if a.Yes {
		state = allowed
	} else {
		a.WorkspaceID, a.UserID = "", ""
	}
	said, err := t.pool.Exec(ctx, `
UPDATE build_gateway_asks SET state = $2, workspace_id = $3, user_id = $4
 WHERE user_code = $1 AND state = $5 AND ends_at > $6`, code, state, a.WorkspaceID, a.UserID, waiting, now)
	if err != nil {
		return fmt.Errorf("device: write an answer down: %w", err)
	}
	if said.RowsAffected() == 0 {
		return ErrCode
	}
	return nil
}

// Sweep forgets the questions whose time is long over, whoever has answered them.
func (t *Tables) Sweep(ctx context.Context, now time.Time) error {
	if _, err := t.pool.Exec(ctx, `DELETE FROM build_gateway_asks WHERE ends_at < $1`, now.Add(-kept)); err != nil {
		return fmt.Errorf("device: forget old questions: %w", err)
	}
	return nil
}

// EndWorkspace forgets the questions that were answered for a workspace, because it is closed.
func (t *Tables) EndWorkspace(ctx context.Context, workspaceID string) error {
	return t.forget(ctx, `workspace_id`, workspaceID)
}

// EndPerson forgets those that a person has answered, because the account is deleted.
func (t *Tables) EndPerson(ctx context.Context, person string) error {
	return t.forget(ctx, `user_id`, person)
}

func (t *Tables) forget(ctx context.Context, column, id string) error {
	if _, err := t.pool.Exec(ctx, `DELETE FROM build_gateway_asks WHERE lower(`+column+`) = lower($1) AND $1 <> ''`, id); err != nil {
		return fmt.Errorf("device: forget the questions of one who goes: %w", err)
	}
	return nil
}
