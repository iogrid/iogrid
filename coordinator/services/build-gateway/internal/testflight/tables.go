package testflight

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

// KeyInfo is all that anybody ever sees of a key.
type KeyInfo struct {
	KeyID string    `json:"key_id"`
	Kind  string    `json:"kind"` // team or individual
	SetAt time.Time `json:"set_at"`
}

// Upload is one app on its way to TestFlight, as the customer sees it.
type Upload struct {
	BuildID string `json:"build_id"`
	File    string `json:"file"`
	State   State  `json:"state"`
	// Message says in one or two sentences how it stands and what somebody can do.
	Message string `json:"message"`
	// Reason is for programs: why it has failed, what Apple asks, or what we do not see. The rest are the words above.
	Reason Reason `json:"reason,omitempty"`
	// AppleSays are Apple's own words, if there are any.
	AppleSays   string     `json:"apple_says,omitempty"`
	BundleID    string     `json:"bundle_id"`
	Version     string     `json:"version"`
	BuildNumber string     `json:"build_number"`
	KeyID       string     `json:"key_id"`
	Bytes       int64      `json:"bytes"`
	BytesSent   int64      `json:"bytes_sent"`
	StartedAt   time.Time  `json:"started_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
}

// job is an Upload with what only the one who works on it needs.
type job struct {
	Upload
	workspaceID, userID, sha256, md5 string

	appleUpload, appleFile string // Apple's IDs of the reservation
	partsDone              int
	// committed is written down before Apple hears that the file is whole. From then on no new reservation is made
	// without Apple's word that this one has failed.
	committed   bool
	taken       bool       // Apple has said that it has the whole file
	handedAt    *time.Time // since when Apple is asked how it stands
	silentSince *time.Time // since when Apple is through with it and says nothing about testers
	tries       int        // that have come to nothing since it last went on
	refusals    int        // of Apple's in a row, about an upload that it has or may have
	nextAt      time.Time
	lease       string
}

const (
	leaseLasts = 2 * time.Minute
	// mostOpen is how many apps of one workspace are on their way to Apple at once: a large file keeps one worker busy for
	// minutes, and all customers share them.
	mostOpen = 3
	// keptFor is how long an upload that is over stays on the page.
	keptFor = 90 * 24 * time.Hour
)

// errLost: this upload is not ours any more. It has ended, or another pod has it.
var errLost = errors.New("testflight: the lease of an upload is lost")

// Tables are the keys and the uploads in the database.
type Tables struct{ pool *pgxpool.Pool }

// NewTables needs EnsureSchema before anything else.
func NewTables(pool *pgxpool.Pool) *Tables { return &Tables{pool: pool} }

// EnsureSchema makes the tables. Every pod may call it at any time. A new column comes with its own ALTER TABLE ... ADD COLUMN
// IF NOT EXISTS below, never by a change up here.
func (t *Tables) EnsureSchema(ctx context.Context) error {
	if _, err := t.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_apple_keys (
    workspace_id TEXT PRIMARY KEY,
    key_id       TEXT NOT NULL,
    kind         TEXT NOT NULL,             -- team or individual
    sealed       BYTEA NOT NULL,            -- AES-256-GCM, bound to workspace_id and key_id
    user_id      TEXT NOT NULL DEFAULT '',  -- who gave it; empty if an API key of nobody did
    set_at       TIMESTAMPTZ NOT NULL
);
CREATE TABLE IF NOT EXISTS build_gateway_testflight (
    build_id     TEXT NOT NULL,
    file         TEXT NOT NULL,             -- the name of the result
    workspace_id TEXT NOT NULL,
    user_id      TEXT NOT NULL DEFAULT '',  -- who has sent it, in the same way
    key_id       TEXT NOT NULL,
    bundle_id    TEXT NOT NULL,
    version      TEXT NOT NULL,
    build_number TEXT NOT NULL,
    bytes        BIGINT NOT NULL,
    sha256       TEXT NOT NULL,
    md5          TEXT NOT NULL DEFAULT '',  -- Apple asks for this one
    state        TEXT NOT NULL,
    reason       TEXT NOT NULL DEFAULT '',
    apple_says   TEXT NOT NULL DEFAULT '',
    apple_upload TEXT NOT NULL DEFAULT '',
    apple_file   TEXT NOT NULL DEFAULT '',
    parts_done   INTEGER NOT NULL DEFAULT 0,
    bytes_sent   BIGINT NOT NULL DEFAULT 0,
    committed    BOOLEAN NOT NULL DEFAULT false,
    taken        BOOLEAN NOT NULL DEFAULT false,
    handed_at    TIMESTAMPTZ,
    silent_since TIMESTAMPTZ,
    tries        INTEGER NOT NULL DEFAULT 0,
    refusals     INTEGER NOT NULL DEFAULT 0,
    started_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    ended_at     TIMESTAMPTZ,
    next_at      TIMESTAMPTZ NOT NULL,
    lease        TEXT NOT NULL DEFAULT '',  -- of the worker that has it
    busy_until   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (build_id, file)
);
CREATE INDEX IF NOT EXISTS build_gateway_testflight_next ON build_gateway_testflight (next_at) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS build_gateway_testflight_whose ON build_gateway_testflight (workspace_id);`); err != nil {
		return fmt.Errorf("testflight: ensure schema: %w", err)
	}
	return nil
}

// endOpen ends uploads that are not over. Whoever works on one loses its lease by that, and tells Apple nothing more.
func endOpen(ctx context.Context, tx pgx.Tx, why Reason, now time.Time, where string, args ...any) error {
	_, err := tx.Exec(ctx, `
UPDATE build_gateway_testflight SET state = $1, reason = $2, apple_says = '', ended_at = $3, updated_at = $3, lease = '', busy_until = $3
 WHERE ended_at IS NULL AND (`+where+`)`, append([]any{Failed, why, now}, args...)...)
	return err
}

// setKey keeps a key in place of before, which is what sealedKey gave when Apple was not asked yet. If that is not there any
// more, somebody has deleted or replaced it meanwhile, and that holds.
func (t *Tables) setKey(ctx context.Context, workspaceID, userID string, k *KeyInfo, sealed, before []byte) error {
	if err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		for _, id := range []string{workspaceID, userID} { // the account of the person may be deleted, too
			if id == "" {
				continue
			}
			if err := store.KeepOpen(ctx, tx, id); err != nil {
				return err
			}
		}
		keep, args := `INSERT INTO build_gateway_apple_keys (workspace_id, key_id, kind, sealed, user_id, set_at) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (workspace_id) DO NOTHING`,
			[]any{workspaceID, k.KeyID, k.Kind, sealed, userID, k.SetAt}
		if before != nil { // no two are the same, also not of one key: each has a random part
			keep = `UPDATE build_gateway_apple_keys SET key_id = $2, kind = $3, sealed = $4, user_id = $5, set_at = $6 WHERE workspace_id = $1 AND sealed = $7`
			args = append(args, before)
		}
		tag, err := tx.Exec(ctx, keep, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return &Problem{KeyChanged, "Somebody has deleted or changed the Apple key of this account while we asked Apple about yours, so we have not kept yours. Look which key is there now. If you still want yours, give it again."}
		}
		return endOpen(ctx, tx, keyGone, k.SetAt, `workspace_id = $4 AND key_id <> $5`, workspaceID, k.KeyID)
	}); err != nil {
		return fmt.Errorf("testflight: keep a key: %w", err)
	}
	return nil
}

func (t *Tables) key(ctx context.Context, workspaceID string) (*KeyInfo, error) {
	var k KeyInfo
	err := t.pool.QueryRow(ctx, `SELECT key_id, kind, set_at FROM build_gateway_apple_keys WHERE workspace_id = $1`, workspaceID).Scan(&k.KeyID, &k.Kind, &k.SetAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("testflight: look for a key: %w", err)
	}
	return &k, nil
}

// sealedKey is the key with this ID, or without one whichever is there. Nil: there is none.
func (t *Tables) sealedKey(ctx context.Context, workspaceID, keyID string) ([]byte, error) {
	var sealed []byte
	err := t.pool.QueryRow(ctx, `SELECT sealed FROM build_gateway_apple_keys WHERE workspace_id = $1 AND $2 IN ('', key_id)`, workspaceID, keyID).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("testflight: read a key: %w", err)
	}
	return sealed, nil
}

func (t *Tables) removeKey(ctx context.Context, workspaceID string, now time.Time) error {
	if err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_apple_keys WHERE workspace_id = $1`, workspaceID); err != nil {
			return err
		}
		return endOpen(ctx, tx, keyGone, now, `workspace_id = $4`, workspaceID)
	}); err != nil {
		return fmt.Errorf("testflight: delete a key: %w", err)
	}
	return nil
}

const shown = `build_id, file, state, reason, apple_says, bundle_id, version, build_number, key_id, bytes, bytes_sent, started_at, updated_at, ended_at,
 committed, taken, tries`

func (j *job) shown() []any {
	return []any{&j.BuildID, &j.File, &j.State, &j.Reason, &j.AppleSays, &j.BundleID, &j.Version, &j.BuildNumber, &j.KeyID, &j.Bytes, &j.BytesSent,
		&j.StartedAt, &j.UpdatedAt, &j.EndedAt, &j.committed, &j.taken, &j.tries}
}

// begin writes an upload down. One that is on its way or through is returned as it is; one that has failed begins again, and
// goes on with what Apple has of it already.
func (t *Tables) begin(ctx context.Context, j *job, now time.Time) (*Upload, error) {
	var got job
	err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		if err := store.KeepOpen(ctx, tx, j.workspaceID); err != nil {
			return err
		}
		// The key stays until this is written down, so that whoever deletes it finds the upload. The lock also puts two
		// orders of one workspace behind each other.
		err := tx.QueryRow(ctx, `SELECT key_id FROM build_gateway_apple_keys WHERE workspace_id = $1 FOR UPDATE`, j.workspaceID).Scan(&j.KeyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return noKey()
		}
		if err != nil {
			return err
		}
		look := func() error {
			return tx.QueryRow(ctx, `SELECT `+shown+` FROM build_gateway_testflight WHERE build_id = $1 AND file = $2`, j.BuildID, j.File).Scan(got.shown()...)
		}
		switch err := look(); {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case got.EndedAt == nil || got.State == Ready:
			return nil
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM build_gateway_testflight WHERE workspace_id = $1 AND ended_at IS NULL AND state = $2`,
			j.workspaceID, Uploading).Scan(&open); err != nil {
			return err
		}
		if open >= mostOpen {
			return &Problem{TooMany, fmt.Sprintf("%d apps of this account are on their way to Apple already. Send this one when one of them is there.", open)}
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_testflight AS u (build_id, file, workspace_id, user_id, key_id, bundle_id, version, build_number, bytes, sha256, state, started_at, updated_at, next_at, busy_until)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12, $12, $12)
ON CONFLICT (build_id, file) DO UPDATE SET user_id = $4, key_id = $5, state = $11, reason = '', apple_says = '', tries = 0, refusals = 0, handed_at = NULL, silent_since = NULL,
 started_at = $12, updated_at = $12, ended_at = NULL, next_at = $12, lease = '', busy_until = $12`,
			j.BuildID, j.File, j.workspaceID, j.userID, j.KeyID, j.BundleID, j.Version, j.BuildNumber, j.Bytes, j.sha256, Uploading, now); err != nil {
			return err
		}
		return look()
	})
	if err != nil {
		return nil, fmt.Errorf("testflight: begin an upload: %w", err)
	}
	return got.view(), nil
}

func (t *Tables) uploads(ctx context.Context, workspaceID, buildID string) ([]Upload, error) {
	rows, err := t.pool.Query(ctx, `SELECT `+shown+` FROM build_gateway_testflight WHERE workspace_id = $1 AND build_id = $2 ORDER BY file`, workspaceID, buildID)
	if err != nil {
		return nil, fmt.Errorf("testflight: list uploads: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Upload, error) {
		var j job
		err := row.Scan(j.shown()...)
		return *j.view(), err
	})
	if err != nil {
		return nil, fmt.Errorf("testflight: list uploads: %w", err)
	}
	return all, nil
}

// claim takes the next upload that somebody has to look after. Nil: there is none.
func (t *Tables) claim(ctx context.Context, lease string, now time.Time) (*job, error) {
	j := &job{lease: lease}
	err := t.pool.QueryRow(ctx, `
UPDATE build_gateway_testflight SET lease = $1, busy_until = $2
 WHERE (build_id, file) = (SELECT build_id, file FROM build_gateway_testflight WHERE ended_at IS NULL AND next_at <= $3 AND busy_until <= $3
                            ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING `+shown+`, workspace_id, user_id, sha256, md5, apple_upload, apple_file, parts_done, handed_at, silent_since, refusals, next_at`,
		lease, now.Add(leaseLasts), now).
		Scan(append(j.shown(), &j.workspaceID, &j.userID, &j.sha256, &j.md5, &j.appleUpload, &j.appleFile, &j.partsDone, &j.handedAt, &j.silentSince, &j.refusals, &j.nextAt)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("testflight: claim an upload: %w", err)
	}
	return j, nil
}

// extend keeps the lease of a long upload.
func (t *Tables) extend(ctx context.Context, j *job, now time.Time) error {
	return ours(t.pool.Exec(ctx, `UPDATE build_gateway_testflight SET busy_until = $4 WHERE build_id = $1 AND file = $2 AND lease = $3`,
		j.BuildID, j.File, j.lease, now.Add(leaseLasts)))
}

// save writes down how it stands. free also gives the lease back.
func (t *Tables) save(ctx context.Context, j *job, now time.Time, free bool) error {
	return ours(t.pool.Exec(ctx, `
UPDATE build_gateway_testflight SET state = $4, reason = $5, apple_says = $6, md5 = $7, apple_upload = $8, apple_file = $9, parts_done = $10, bytes_sent = $11,
 committed = $12, handed_at = $13, silent_since = $14, tries = $15, next_at = $16, ended_at = $17, updated_at = $18, taken = $20, refusals = $21,
 lease = CASE WHEN $19 THEN '' ELSE lease END, busy_until = CASE WHEN $19 THEN $18 ELSE busy_until END
 WHERE build_id = $1 AND file = $2 AND lease = $3`,
		j.BuildID, j.File, j.lease, j.State, j.Reason, j.AppleSays, j.md5, j.appleUpload, j.appleFile, j.partsDone, j.BytesSent,
		j.committed, j.handedAt, j.silentSince, j.tries, j.nextAt, j.EndedAt, now, free, j.taken, j.refusals))
}

// Tidy forgets the uploads that are long over, and what closed accounts have left here: an older image that closes one does
// not know these tables.
func (t *Tables) Tidy(ctx context.Context, now time.Time) error {
	if _, err := t.pool.Exec(ctx, `DELETE FROM build_gateway_testflight WHERE ended_at < $1`, now.Add(-keptFor)); err != nil {
		return fmt.Errorf("testflight: forget old uploads: %w", err)
	}
	rows, err := t.pool.Query(ctx, `
SELECT workspace_id FROM build_gateway_closed_workspaces
 WHERE lower(workspace_id) IN (SELECT lower(workspace_id) FROM build_gateway_apple_keys UNION SELECT lower(user_id) FROM build_gateway_apple_keys
                         UNION SELECT lower(workspace_id) FROM build_gateway_testflight UNION SELECT lower(user_id) FROM build_gateway_testflight)`)
	if err != nil {
		return fmt.Errorf("testflight: look for closed accounts: %w", err)
	}
	gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("testflight: look for closed accounts: %w", err)
	}
	for _, id := range gone { // of a workspace or of a person
		if err := errors.Join(t.EndWorkspace(ctx, id), t.EndPerson(ctx, id)); err != nil {
			return err
		}
	}
	return nil
}

// EndWorkspace deletes the key and the uploads of a workspace, because it is closed. What Apple has stays with Apple, in the
// customer's own account.
func (t *Tables) EndWorkspace(ctx context.Context, workspaceID string) error {
	return t.forget(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_apple_keys WHERE lower(workspace_id) = lower($1)`, workspaceID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM build_gateway_testflight WHERE lower(workspace_id) = lower($1)`, workspaceID)
		return err
	})
}

// EndPerson deletes the keys that a person has given in whatever workspace, because the account is deleted, and ends what
// goes on with them or was sent by that person. What is over stays, without the name of who has sent it.
func (t *Tables) EndPerson(ctx context.Context, person string) error {
	if person == "" { // that is how a key given over the API looks
		return nil
	}
	return t.forget(ctx, func(tx pgx.Tx) error {
		now := time.Now()
		if err := endOpen(ctx, tx, keyGone, now,
			`workspace_id IN (SELECT workspace_id FROM build_gateway_apple_keys WHERE lower(user_id) = lower($4) FOR UPDATE)`, person); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_apple_keys WHERE lower(user_id) = lower($1)`, person); err != nil {
			return err
		}
		if err := endOpen(ctx, tx, senderGone, now, `lower(user_id) = lower($4)`, person); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE build_gateway_testflight SET user_id = '' WHERE lower(user_id) = lower($1)`, person)
		return err
	})
}

func (t *Tables) forget(ctx context.Context, what func(pgx.Tx) error) error {
	if err := pgx.BeginFunc(ctx, t.pool, what); err != nil {
		return fmt.Errorf("testflight: forget the keys and uploads of one who goes: %w", err)
	}
	return nil
}
