// Package direct gives a customer's program the pass with which it goes straight to a computer, takes the receipts that
// the computer hands in for it, and settles each pass in the ledger (docs/contracts/direct-v1.md).
//
// A pass is one call in the ledger, held at its most before the pass is signed. A receipt says everything that was used
// so far, so the highest one counts, in whatever order and however often they come. The row of a pass stops changing
// when it gets its ended_at, and only then the ledger hears the sum: whoever dies in between says the same sum again,
// and the ledger takes the first one.
package direct

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

const (
	// perKey is how many doors, each to one computer, an API key may have for one kind of work at the same time. A pass
	// that renews another one takes its place.
	perKey = 4
	// passesPerKey is far more than perKey doors need, also when they use up a pass every minute. It ends a loop.
	passesPerKey = 64

	// Without this many receipts in a day a customer gets no pass until they are older.
	missingAllowed = 3
	missingFor     = 24 * time.Hour
)

// Table has a row for each pass.
type Table struct {
	pool *pgxpool.Pool
	now  func() time.Time // a test has its own
}

func NewTable(pool *pgxpool.Pool) *Table { return &Table{pool: pool, now: time.Now} }

// EnsureSchema makes the table, also while two pods start.
func (t *Table) EnsureSchema(ctx context.Context) error {
	if _, err := t.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_direct_passes (
    jti          text PRIMARY KEY,
    workspace_id text NOT NULL,
    key_name     text NOT NULL,
    ordered_by   text NOT NULL,
    run_id       text NOT NULL,
    provider_id  text NOT NULL,
    owner_id     text NOT NULL,
    kind         text NOT NULL,
    most         bigint NOT NULL CHECK (most >= 0),
    own          boolean NOT NULL,
    signs        bytea NOT NULL CHECK (octet_length(signs) = 32),
    issued_at    timestamptz NOT NULL,
    expires_at   timestamptz NOT NULL,
    signed       bigint NOT NULL DEFAULT 0 CHECK (signed BETWEEN 0 AND most),
    counted      bigint NOT NULL DEFAULT 0 CHECK (counted >= 0),
    ended_at     timestamptz,
    closed_at    timestamptz CHECK (closed_at IS NULL OR ended_at IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS build_gateway_direct_passes_of ON build_gateway_direct_passes (workspace_id, expires_at);
CREATE INDEX IF NOT EXISTS build_gateway_direct_passes_at ON build_gateway_direct_passes (run_id, expires_at);
CREATE INDEX IF NOT EXISTS build_gateway_direct_passes_open ON build_gateway_direct_passes (expires_at) WHERE closed_at IS NULL;`); err != nil {
		return fmt.Errorf("direct: schema: %w", err)
	}
	return nil
}

// given is a pass before it is signed.
type given struct {
	jti, workspace, key, orderedBy string
	run, provider, owner, kind     string
	most                           int64
	own                            bool
	signs                          [32]byte
	issued, expires                time.Time
}

// errTooMany: the key has as many doors as it may have.
var errTooMany = errors.New("direct: this key has as many passes as it may have")

// insert stores a pass. Nothing is stored for a workspace, a person or the owner of a computer who has gone:
// builds.ErrWorkspaceClosed. So what is there when they go is ended with them, and nothing comes later.
func (t *Table) insert(ctx context.Context, p given) error {
	err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		// The id of a person in a key of the settings may have capitals.
		for _, id := range []string{p.workspace, strings.ToLower(p.orderedBy), strings.ToLower(p.owner)} {
			if id == "" {
				continue
			}
			if err := store.KeepOpen(ctx, tx, id); err != nil {
				return err
			}
		}
		// One pass of a key after the other, so that none comes past the limit beside another.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('direct of ' || $1 || '/' || $2, 0))`, p.workspace, p.key); err != nil {
			return err
		}
		var doors, passes int
		if err := tx.QueryRow(ctx, `
SELECT count(DISTINCT (signs, run_id)) FILTER (WHERE signs <> $5 OR run_id <> $6), count(*) FROM build_gateway_direct_passes
 WHERE workspace_id = $1 AND key_name = $2 AND kind = $3 AND expires_at > $4 AND ended_at IS NULL`,
			p.workspace, p.key, p.kind, p.issued, p.signs[:], p.run).Scan(&doors, &passes); err != nil {
			return err
		}
		if doors >= perKey || passes >= passesPerKey {
			return errTooMany
		}
		_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_direct_passes (jti, workspace_id, key_name, ordered_by, run_id, provider_id, owner_id, kind, most, own, signs, issued_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			p.jti, p.workspace, p.key, p.orderedBy, p.run, p.provider, p.owner, p.kind, p.most, p.own, p.signs[:], p.issued, p.expires)
		return err
	})
	if err != nil {
		return fmt.Errorf("direct: store a pass: %w", err)
	}
	return nil
}

// end ends a pass that nobody got.
func (t *Table) end(ctx context.Context, jti string) error {
	_, err := t.pool.Exec(ctx, `UPDATE build_gateway_direct_passes SET ended_at = $2 WHERE jti = $1 AND ended_at IS NULL`, jti, t.now())
	return err
}

// missing says whether too many passes of a workspace have ended without their receipts. A computer counts an answer a
// moment before its receipt comes, so only one that is not half paid is without them.
func (t *Table) missing(ctx context.Context, workspace string) (bool, error) {
	var n int
	if err := t.pool.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_direct_passes
 WHERE workspace_id = $1 AND NOT own AND ended_at > $2 AND signed * 2 < least(counted, most)`,
		workspace, t.now().Add(-missingFor)).Scan(&n); err != nil {
		return false, fmt.Errorf("direct: receipts that are missing: %w", err)
	}
	return n >= missingAllowed, nil
}

// doors says how many doors of each workspace have a pass to each of these runs.
func (t *Table) doors(ctx context.Context, runs []string) (map[string]map[string]int, error) {
	rows, err := t.pool.Query(ctx, `
SELECT run_id, workspace_id, count(DISTINCT signs)::int FROM build_gateway_direct_passes
 WHERE run_id = ANY ($1) AND expires_at > $2 AND ended_at IS NULL GROUP BY 1, 2`, runs, t.now())
	if err != nil {
		return nil, fmt.Errorf("direct: passes that stand: %w", err)
	}
	all := map[string]map[string]int{}
	var run, workspace string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&run, &workspace, &n}, func() error {
		if all[run] == nil {
			all[run] = map[string]int{}
		}
		all[run][workspace] = n
		return nil
	}); err != nil {
		return nil, fmt.Errorf("direct: passes that stand: %w", err)
	}
	return all, nil
}

// before is what a key has had: the computers of the passes in not, and the runs that the door with signs has a pass to
// now, the one that is over first before the others.
func (t *Table) before(ctx context.Context, workspace, key, kind string, not []string, signs [32]byte) (without map[string]bool, runs []string, err error) {
	if not == nil {
		not = []string{} // nil would be NULL, and nothing is equal to that
	}
	rows, err := t.pool.Query(ctx, `
SELECT jti = ANY ($4), provider_id, run_id, signs = $5 AND expires_at > $6, expires_at FROM build_gateway_direct_passes
 WHERE workspace_id = $1 AND key_name = $2 AND kind = $3 AND (jti = ANY ($4) OR signs = $5 AND expires_at > $6)`,
		workspace, key, kind, not, signs[:], t.now())
	if err != nil {
		return nil, nil, fmt.Errorf("direct: passes of before: %w", err)
	}
	without, last := map[string]bool{}, map[string]time.Time{}
	var left, has bool
	var provider, run string
	var expires time.Time
	if _, err := pgx.ForEachRow(rows, []any{&left, &provider, &run, &has, &expires}, func() error {
		if left {
			without[provider] = true
		}
		if has && expires.After(last[run]) {
			last[run] = expires
		}
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("direct: passes of before: %w", err)
	}
	runs = slices.SortedFunc(maps.Keys(last), func(a, b string) int {
		if c := last[a].Compare(last[b]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return without, runs, nil
}

// standing is a pass as the computer finds it that hands in a receipt.
type standing struct {
	signs [32]byte
	most  int64
}

// of returns the passes to this computer among these.
func (t *Table) of(ctx context.Context, provider string, jtis []string) (map[string]standing, error) {
	rows, err := t.pool.Query(ctx, `SELECT jti, signs, most FROM build_gateway_direct_passes
 WHERE jti = ANY ($1) AND provider_id = $2 AND NOT own`, jtis, provider)
	if err != nil {
		return nil, fmt.Errorf("direct: passes of a computer: %w", err)
	}
	all := map[string]standing{}
	var jti string
	var signs []byte
	var most int64
	if _, err := pgx.ForEachRow(rows, []any{&jti, &signs, &most}, func() error {
		all[jti] = standing{[32]byte(signs), most}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("direct: passes of a computer: %w", err)
	}
	return all, nil
}

// put keeps the higher amounts. After the end of a pass nothing changes any more: taken is false then.
func (t *Table) put(ctx context.Context, jti string, signed, counted int64, ended bool) (taken bool, err error) {
	tag, err := t.pool.Exec(ctx, `
UPDATE build_gateway_direct_passes SET signed = greatest(signed, least($2, most)), counted = greatest(counted, $3), ended_at = CASE WHEN $4 THEN $5::timestamptz END
 WHERE jti = $1 AND ended_at IS NULL`, jti, signed, counted, ended, t.now())
	if err != nil {
		return false, fmt.Errorf("direct: keep a receipt: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// these are the passes that fit. Whoever changes several locks them in the same order as everybody else, so that two
// that do it at the same time never wait for each other in a ring.
func these(fit string) string {
	return ` WHERE jti IN (SELECT jti FROM build_gateway_direct_passes WHERE ` + fit + ` ORDER BY jti FOR UPDATE)`
}

// errNotSettled: program-gateway settles a pass within half a minute of its end.
var errNotSettled = errors.New("direct: some passes are not settled yet")

// EndWorkspace ends the passes of a workspace whose owner deletes the account, and forgets them. What was signed until
// now is charged first: until then it returns an error, and whoever has called calls again. The workspace has to be
// closed before, so that no pass comes after this (insert).
func (t *Table) EndWorkspace(ctx context.Context, workspace string) error {
	return t.leave(ctx, `lower(workspace_id) = lower($1)`, workspace)
}

// EndPerson is EndWorkspace for the passes that a person has asked for in the workspace of somebody else, and for those
// to the computers of this person.
func (t *Table) EndPerson(ctx context.Context, person string) error {
	return t.leave(ctx, `(lower(ordered_by) = lower($1) OR lower(owner_id) = lower($1))`, person)
}

func (t *Table) leave(ctx context.Context, whose, id string) error {
	if id == "" {
		return nil
	}
	now := t.now()
	_, err := t.pool.Exec(ctx, `UPDATE build_gateway_direct_passes SET ended_at = $2`+these(`ended_at IS NULL AND `+whose), id, now)
	if no, ok := errors.AsType[*pgconn.PgError](err); ok && no.Code == "42P01" {
		return nil // undefined_table: program-gateway has never run here
	}
	if err != nil {
		return fmt.Errorf("direct: end the passes of somebody who leaves: %w", err)
	}
	// What billing-svc has given up waits for nobody: then it is free, whatever was signed.
	if _, err := t.pool.Exec(ctx, `DELETE FROM build_gateway_direct_passes`+these(`(closed_at IS NOT NULL OR own OR issued_at < $2) AND `+whose),
		id, now.Add(-givenUp-time.Minute)); err != nil {
		return fmt.Errorf("direct: forget the passes of somebody who leaves: %w", err)
	}
	var left bool
	if err := t.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM build_gateway_direct_passes WHERE `+whose+`)`, id).Scan(&left); err != nil {
		return fmt.Errorf("direct: what is left of somebody who leaves: %w", err)
	}
	if left {
		return errNotSettled
	}
	return nil
}
