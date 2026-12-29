package programs

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnsureAll adds what only build-gateway writes to the tables that the doors see as well (programs.go).
func (t *Tables) EnsureAll(ctx context.Context) error {
	if err := t.EnsureSchema(ctx); err != nil {
		return err
	}
	_, err := t.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
ALTER TABLE programs
    ADD COLUMN IF NOT EXISTS order_print BYTEA,                       -- what was ordered, to tell the same order from another one
    ADD COLUMN IF NOT EXISTS image_mib   INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS price       BIGINT  NOT NULL DEFAULT 0,  -- of a minute of one copy, in 0.000000001 GRID
    ADD COLUMN IF NOT EXISTS lasts_until TIMESTAMPTZ,                 -- set from one day before the credit ends
    ADD COLUMN IF NOT EXISTS stop_why    TEXT NOT NULL DEFAULT '';    -- a sentence of ours; empty: its customer stopped it
ALTER TABLE program_runs
    ADD COLUMN IF NOT EXISTS owner_id         TEXT    NOT NULL DEFAULT '', -- of the computer
    ADD COLUMN IF NOT EXISTS hold             TEXT    NOT NULL DEFAULT '', -- open or closed; empty: none was asked for
    ADD COLUMN IF NOT EXISTS slice            INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS reserved_minutes INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS charged          BIGINT  NOT NULL DEFAULT 0, -- once its hold is closed
    ADD COLUMN IF NOT EXISTS refused          TEXT    NOT NULL DEFAULT '', -- why billing-svc gives no more
    ADD COLUMN IF NOT EXISTS unanswered_since TIMESTAMPTZ,             -- by billing-svc
    ADD COLUMN IF NOT EXISTS retry            BOOLEAN NOT NULL DEFAULT false, -- its computer could not, or did not go on with it
    ADD COLUMN IF NOT EXISTS settled          BOOLEAN NOT NULL DEFAULT false, -- over, and its hold is closed
    ADD COLUMN IF NOT EXISTS next_at          TIMESTAMPTZ NOT NULL DEFAULT now(), -- when somebody looks at it again
    ADD COLUMN IF NOT EXISTS poked            BOOLEAN NOT NULL DEFAULT false, -- something has changed: look at once
    ADD COLUMN IF NOT EXISTS busy_until       TIMESTAMPTZ,             -- the lease of the pod that looks at it
    ADD COLUMN IF NOT EXISTS log_begin        BIGINT  NOT NULL DEFAULT 0, -- of what is kept, in bytes
    ADD COLUMN IF NOT EXISTS log_end          BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS log_got          BIGINT  NOT NULL DEFAULT 0; -- how far its computer has sent it
CREATE INDEX IF NOT EXISTS program_runs_due ON program_runs (next_at) WHERE NOT settled;
CREATE TABLE IF NOT EXISTS program_logs (
    run_id TEXT   NOT NULL REFERENCES program_runs (id) ON DELETE CASCADE,
    begins BIGINT NOT NULL,
    text   BYTEA  NOT NULL,                   -- empty, but in parts from before there was "sealed"
    PRIMARY KEY (run_id, begins)
);
ALTER TABLE program_logs
    ADD COLUMN IF NOT EXISTS sealed BYTEA;    -- the text, encrypted`)
	if err != nil {
		return fmt.Errorf("programs: ensure the rest of the schema: %w", err)
	}
	return nil
}

// program is a row of programs, run one of program_runs.
type program struct {
	ID, WorkspaceID, UserID, KeyName string
	Order                            Order // without its arguments and the values of its settings
	State                            State
	Reason                           string
	CreatedAt                        time.Time
	StopAt, EndedAt                  *time.Time
	StopWhy                          string
	ImageMiB                         int
	Price                            int64
	Ours                             bool
	LastsUntil                       *time.Time
	// WasReady: a copy of it was ready on some computer, and has answered there if it has a port. So it can be done.
	// Only one fills it in.
	WasReady bool
}

const programColumns = `p.id, p.workspace_id, p.user_id, p.key_name, p.spec, p.state, p.reason, p.created_at, p.stop_at, p.stop_why, p.ended_at,
	p.image_mib, p.price, p.ours, p.lasts_until`

// someSettings stands in the table and in the queue in place of the names of the settings: that there are some.
const someSettings = "*"

func (p *program) columns() []any {
	return []any{&p.ID, &p.WorkspaceID, &p.UserID, &p.KeyName, &p.Order, &p.State, &p.Reason, &p.CreatedAt, &p.StopAt, &p.StopWhy, &p.EndedAt,
		&p.ImageMiB, &p.Price, &p.Ours, &p.LastsUntil}
}

type run struct {
	ID, ProgramID, WorkloadID, ProviderID string
	Copy                                  int
	State                                 State
	Reason                                string
	ExitCode                              *int
	CreatedAt                             time.Time
	ReadyAt, EndedAt                      *time.Time
	OwnerID, Hold, Refused                string
	Slice, ReservedMinutes                int
	Charged                               int64
	UnansweredSince                       *time.Time
	Retry, Settled                        bool
	NextAt                                time.Time
	BusyUntil                             *time.Time
	AnswersFrom, AnswersTo                *time.Time // these five are program-gateway's (proof.go)
	SilentSecs                            int
	AskedSince, AskedAt                   *time.Time
}

const runColumns = `r.id, r.program_id, r.workload_id, r.provider_id, r.copy, r.state, r.reason, r.exit_code, r.created_at, r.ready_at,
	r.ended_at, r.owner_id, r.hold, r.refused, r.slice, r.reserved_minutes, r.charged, r.unanswered_since, r.retry, r.settled, r.next_at, r.busy_until, ` + answerColumns

const answerColumns = `r.answers_from, r.answers_to, r.silent_secs, r.asked_since, r.asked_at`

func (r *run) answers() []any {
	return []any{&r.AnswersFrom, &r.AnswersTo, &r.SilentSecs, &r.AskedSince, &r.AskedAt}
}

func (r *run) columns() []any {
	return append([]any{&r.ID, &r.ProgramID, &r.WorkloadID, &r.ProviderID, &r.Copy, &r.State, &r.Reason, &r.ExitCode, &r.CreatedAt, &r.ReadyAt,
		&r.EndedAt, &r.OwnerID, &r.Hold, &r.Refused, &r.Slice, &r.ReservedMinutes, &r.Charged, &r.UnansweredSince, &r.Retry, &r.Settled, &r.NextAt, &r.BusyUntil},
		r.answers()...)
}

const (
	holdOpen   = "open"
	holdClosed = "closed"
)

// errLost: another pod has the lease of the run now, so nothing was written.
var errLost = errors.New("programs: somebody else looks at this run")

// lease is how long one pod has a run for itself, stepWait how long it may take for it. It writes only as
// long as the lease is its own: the end of the lease is the fencing token.
const (
	lease    = 2 * time.Minute
	stepWait = time.Minute
)

// claim gives this pod some runs that are due, each to one pod only: of those that where names, with args from
// $1 on.
func (s *Service) claim(ctx context.Context, most int, where string, args ...any) ([]string, time.Time, error) {
	now := s.now().Truncate(time.Microsecond) // as the database keeps it
	until := now.Add(lease)
	n := len(args)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
UPDATE program_runs SET busy_until = $%[2]d, poked = false WHERE id IN (
    SELECT id FROM program_runs WHERE NOT settled AND (next_at <= $%[1]d OR poked) AND (busy_until IS NULL OR busy_until <= $%[1]d) AND %[4]s
     ORDER BY next_at LIMIT $%[3]d FOR UPDATE SKIP LOCKED) RETURNING id`, n+1, n+2, n+3, where), append(args, now, until, most)...)
	if err != nil {
		return nil, until, fmt.Errorf("programs: claim: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, until, fmt.Errorf("programs: claim: %w", err)
	}
	return ids, until, nil
}

// one returns a run and its program, ErrNotFound for none.
func (s *Service) one(ctx context.Context, runID string) (*program, *run, error) {
	var p program
	var r run
	err := s.pool.QueryRow(ctx, `
SELECT `+programColumns+`, `+runColumns+`, EXISTS (SELECT FROM program_runs w WHERE w.program_id = p.id AND w.ready_at IS NOT NULL
       AND (p.port = 0 OR p.ours OR w.answers_from IS NOT NULL))
  FROM program_runs r JOIN programs p ON p.id = r.program_id WHERE r.id = $1`,
		runID).Scan(append(append(p.columns(), r.columns()...), &p.WasReady)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("programs: read a run: %w", err)
	}
	return &p, &r, nil
}

// save writes a run that this pod has the lease of, with its successor if there is one, and what that makes
// of the program: all or nothing.
func (s *Service) save(ctx context.Context, p *program, r *run, successor *run) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// One order for all: the program first. Its copies may change at the same moment in several pods.
		if err := tx.QueryRow(ctx, `SELECT stop_at FROM programs WHERE id = $1 FOR UPDATE`, p.ID).Scan(&p.StopAt); err != nil {
			return err
		}
		if p.StopAt != nil && !r.State.Over() {
			r.State, r.Reason = Stopping, "" // stopped while we looked at it
		}
		// What it has answered comes back: once the end is written it stays the same, and so does the charge.
		err := tx.QueryRow(ctx, `
UPDATE program_runs r SET workload_id = $3, provider_id = $4, state = $5, reason = $6, exit_code = $7, ready_at = $8, ended_at = $9, owner_id = $10,
       hold = $11, refused = CASE WHEN $12 = '' AND $8::timestamptz IS NULL THEN refused ELSE $12 END, slice = $13, reserved_minutes = $14, charged = $15, unanswered_since = $16, retry = $17, settled = $18, next_at = $19
 WHERE id = $1 AND busy_until = $2 RETURNING `+answerColumns,
			r.ID, r.BusyUntil, r.WorkloadID, r.ProviderID, r.State, r.Reason, r.ExitCode, r.ReadyAt, r.EndedAt, r.OwnerID,
			r.Hold, r.Refused, r.Slice, r.ReservedMinutes, r.Charged, r.UnansweredSince, r.Retry, r.Settled, r.NextAt).Scan(r.answers()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return errLost
		}
		if err != nil {
			return err
		}
		// A copy of a program that was stopped meanwhile does not go on.
		if successor != nil && p.StopAt == nil {
			if err := insertRun(ctx, tx, successor); err != nil {
				return err
			}
		}
		return sumUp(ctx, tx, p.ID, s.now())
	})
	if err != nil && !errors.Is(err, errLost) {
		return fmt.Errorf("programs: store a run: %w", err)
	}
	return err
}

func insertRun(ctx context.Context, tx pgx.Tx, r *run) error {
	_, err := tx.Exec(ctx, `INSERT INTO program_runs (id, program_id, copy, state, reason, created_at, next_at, busy_until) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		r.ID, r.ProgramID, r.Copy, r.State, r.Reason, r.CreatedAt, r.NextAt, r.BusyUntil)
	return err
}

// newest is the last run of each copy, the first copy first.
const newest = `SELECT DISTINCT ON (r.copy) r.copy, r.state, r.reason, r.ended_at FROM program_runs r WHERE r.program_id = $1 ORDER BY r.copy, r.created_at DESC, r.id`

// sumUp gives a program the state of its best copy. The row of the program is locked. What it had secret is
// gone once it is over.
func sumUp(ctx context.Context, tx pgx.Tx, programID string, now time.Time) error {
	rows, err := tx.Query(ctx, newest, programID)
	if err != nil {
		return err
	}
	type copyState struct {
		Copy   int
		State  State
		Reason string
		Ended  *time.Time
	}
	copies, err := pgx.CollectRows(rows, pgx.RowToStructByPos[copyState])
	if err != nil || len(copies) == 0 {
		return err
	}
	order := append(slices.Clone(Live), Ended, Stopped, Failed, Gone)
	best := slices.MinFunc(copies, func(a, b copyState) int { return slices.Index(order, a.State) - slices.Index(order, b.State) })
	var ended *time.Time
	if best.State.Over() {
		if ended = &now; best.Ended != nil {
			ended = best.Ended
		}
		for _, c := range copies {
			if c.Ended != nil && c.Ended.After(*ended) {
				ended = c.Ended
			}
		}
		if best.State == Gone {
			best.State = Stopped // it was stopped while its computer was away
		}
	}
	_, err = tx.Exec(ctx, `
UPDATE programs SET state = CASE WHEN $4::timestamptz IS NULL AND stop_at IS NOT NULL THEN 'stopping' ELSE $2 END,
       reason = $3, ended_at = $4, sealed = CASE WHEN $4::timestamptz IS NULL THEN sealed END,
       lasts_until = CASE WHEN $4::timestamptz IS NULL THEN lasts_until END
 WHERE id = $1 AND ended_at IS NULL`, programID, string(best.State), best.Reason, ended)
	return err
}

// release ends the lease of a run that nobody else has taken meanwhile.
func (s *Service) release(ctx context.Context, runID string, until time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE program_runs SET busy_until = NULL WHERE id = $1 AND busy_until = $2`, runID, until)
	return err
}

// poke lets a pod look at a run at once.
func (s *Service) poke(ctx context.Context, runID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE program_runs SET poked = true WHERE id = $1 AND NOT settled`, runID)
	if err != nil {
		return fmt.Errorf("programs: news of a run: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var known bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM program_runs WHERE id = $1)`, runID).Scan(&known); err != nil {
			return fmt.Errorf("programs: news of a run: %w", err)
		}
		if !known {
			return ErrNotFound
		}
	}
	s.wake()
	return nil
}

// tidy removes the logs of runs that ended more than a week ago, and what is over for 30 days.
func (s *Service) tidy(ctx context.Context) error {
	now := s.now()
	_, err := s.pool.Exec(ctx, `DELETE FROM program_logs l USING program_runs r WHERE r.id = l.run_id AND r.ended_at < $1`, now.Add(-logsKept))
	if err == nil {
		_, err = s.pool.Exec(ctx, `
DELETE FROM programs p WHERE p.ended_at < $1 AND NOT EXISTS (SELECT FROM program_runs r WHERE r.program_id = p.id AND NOT r.settled)`, now.Add(-overKept))
	}
	return err
}

// ownWords are the arguments and the settings of an order. They are in no table in the clear and in no log, and
// go to the computer alone. An answer has the names of the settings, as long as the program is not over.
type ownWords struct {
	Arguments []string          `json:"arguments,omitempty"`
	Settings  map[string]string `json:"settings,omitempty"`
}

// sealer encrypts them and what a program writes, with AES-256-GCM, bound to the id of the program or to the place
// in the log, so that a row copied to another one cannot be opened. Its second key is for the print of an order.
type sealer struct {
	aead   cipher.AEAD
	prints []byte
}

// newSealer takes the key of the settings of the service: random text of at least 32 characters. The keys
// here are others than those that builds have of it.
func newSealer(key string) (*sealer, error) {
	if len(key) < 32 {
		return nil, errors.New("the key for customers' settings needs at least 32 characters")
	}
	sum, prints := sha256.Sum256([]byte("programs "+key)), sha256.Sum256([]byte("orders of programs "+key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead, prints[:]}, nil
}

func (s *sealer) seal(programID string, words ownWords) ([]byte, error) {
	plain, err := json.Marshal(words)
	if err != nil {
		return nil, err
	}
	return s.lock(programID, plain)
}

func (s *sealer) open(programID string, sealed []byte) (words ownWords, err error) {
	plain, err := s.unlock(programID, sealed)
	if err != nil {
		return words, fmt.Errorf("programs: the settings of a program: %w", err)
	}
	return words, json.Unmarshal(plain, &words)
}

// lock encrypts, and it can be read only where it belongs. It makes a text longer by sealedMore bytes.
func (s *sealer) lock(where string, plain []byte) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, plain, []byte(where)), nil
}

const sealedMore = 12 + 16

func (s *sealer) unlock(where string, sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("it is gone")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(where))
	if err != nil {
		return nil, fmt.Errorf("it cannot be read: %w", err)
	}
	return plain, nil
}

// print tells whether two orders are the same, and says nothing about their settings to who reads the table.
func (s *sealer) print(o Order) ([]byte, error) {
	text, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, s.prints)
	_, _ = mac.Write(text)
	return mac.Sum(nil), nil
}
