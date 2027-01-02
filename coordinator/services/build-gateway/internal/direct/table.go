// Package direct gives a customer's program the pass with which it goes straight to a computer, takes the receipts that
// the computer hands in for it, and settles each pass in the ledger (docs/contracts/direct-v1.md).
//
// A pass is one call in the ledger, held at its most before the pass is signed. Its row is written before the ledger is
// asked, and gives back what nobody else does. A receipt says everything that was used so far, so the highest one
// counts, in whatever order and however often they come. The row of a pass stops changing when it gets its ended_at, and
// only then the ledger hears the sum: whoever dies in between says the same sum again, and the ledger takes the first one.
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
	perKey = 16
	// passesPerKey is far more than perKey doors need, also when they use up a pass every minute. It ends a loop.
	passesPerKey = 256

	// mostOwed is how many units a door may leave unsigned at one copy. Who signs never has more than two whole passes
	// open there, and the computer says every minute what was signed.
	mostOwed = 2 * mostUnits

	// Passes without their receipts count for missingFor. What one computer counts shuts nobody out: it is not chosen
	// again, and only three owners who say the same of a workspace are believed.
	missingFor     = 24 * time.Hour
	missingHere    = 2 // so many of a workspace, and it gets this computer no more
	missingOwners  = 3 // so many owners, and the workspace gets no pass
	missingAllOver = 3 // so many workspaces, and the computer is the last one for everybody
)

// withoutReceipts are the passes that somebody has used and not signed for. A computer counts an answer a moment before
// its receipt comes, so only one that is not half paid is without them.
const withoutReceipts = `NOT own AND signed * 2 < least(counted, most)`

// owed is what a door has not signed of a pass. Of one that still stands that is all that can be used with it.
func owed(now string) string {
	return fmt.Sprintf(`CASE WHEN own THEN 0 WHEN ended_at IS NULL AND expires_at > %s THEN coalesce(most, %d) - signed
	ELSE greatest(least(counted, most) - signed, 0) END`, now, mostUnits)
}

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
    most         bigint CHECK (most >= 0), -- NULL until the ledger has answered
    own          boolean NOT NULL DEFAULT false,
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
CREATE INDEX IF NOT EXISTS build_gateway_direct_passes_open ON build_gateway_direct_passes (expires_at) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS build_gateway_direct_passes_unpaid ON build_gateway_direct_passes (ended_at) WHERE `+withoutReceipts); err != nil {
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

var (
	// errTooMany: the key has as many doors as it may have.
	errTooMany = errors.New("direct: this key has as many passes as it may have")
	// errOwes: the door has not signed what it has used there.
	errOwes = errors.New("direct: this door has used this computer and not signed for it")
)

// insert stores a pass before the ledger is asked for it, so that nothing is held that has no row. more is how many doors
// of the key may still come beside this one; for a pass that renews another one none. Nothing is stored for a workspace, a
// person or the owner of a computer who has gone: builds.ErrWorkspaceClosed. So what is there when they go is ended with
// them, and nothing comes later.
func (t *Table) insert(ctx context.Context, p given) (more int, err error) {
	err = pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		for _, id := range []string{p.workspace, p.orderedBy, p.owner} {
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
		var doors, holding, passes int // holding: those of the doors that have got something in the ledger
		var renews bool
		var owes int64
		if err := tx.QueryRow(ctx, `
SELECT count(DISTINCT (signs, run_id)) FILTER (WHERE stands AND NOT its), count(DISTINCT (signs, run_id)) FILTER (WHERE stands AND NOT its AND most IS NOT NULL),
       count(*) FILTER (WHERE stands), coalesce(bool_or(stands AND its AND most IS NOT NULL), false), coalesce(sum(owed) FILTER (WHERE its), 0)::bigint
  FROM (SELECT signs, run_id, most, ended_at IS NULL AND expires_at > $4 AS stands, signs = $5 AND run_id = $6 AS its, `+owed("$4")+` AS owed
          FROM build_gateway_direct_passes WHERE workspace_id = $1 AND key_name = $2 AND kind = $3 AND expires_at > $7) p`,
			p.workspace, p.key, p.kind, p.issued, p.signs[:], p.run, p.issued.Add(-missingFor)).Scan(&doors, &holding, &passes, &renews, &owes); err != nil {
			return err
		}
		switch {
		case doors >= perKey || passes >= passesPerKey:
			return errTooMany
		case owes > mostOwed:
			return errOwes
		case !renews:
			more = perKey - 1 - holding
		}
		_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_direct_passes (jti, workspace_id, key_name, ordered_by, run_id, provider_id, owner_id, kind, signs, issued_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			p.jti, p.workspace, p.key, p.orderedBy, p.run, p.provider, p.owner, p.kind, p.signs[:], p.issued, p.expires)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("direct: store a pass: %w", err)
	}
	return more, nil
}

// stands writes down what the ledger has answered. false: the pass was ended meanwhile, because somebody leaves.
func (t *Table) stands(ctx context.Context, p given) (bool, error) {
	tag, err := t.pool.Exec(ctx, `UPDATE build_gateway_direct_passes SET most = $2, own = $3 WHERE jti = $1 AND ended_at IS NULL`, p.jti, p.most, p.own)
	if err != nil {
		return false, fmt.Errorf("direct: what the ledger holds for a pass: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// forget takes away the row of a pass that nobody got and for which nothing is held.
func (t *Table) forget(ctx context.Context, jti string) error {
	_, err := t.pool.Exec(ctx, `DELETE FROM build_gateway_direct_passes WHERE jti = $1`, jti)
	return err
}

// end ends a pass that nobody got. The next round tells the ledger.
func (t *Table) end(ctx context.Context, jti string) error {
	_, err := t.pool.Exec(ctx, `UPDATE build_gateway_direct_passes SET ended_at = $2 WHERE jti = $1 AND ended_at IS NULL`, jti, t.now())
	return err
}

// missing says whether the computers of too many owners have missed the receipts of a workspace. Whoever orders there
// himself is not one of them, and neither is the one who asks.
func (t *Table) missing(ctx context.Context, workspace, asks string) (bool, error) {
	var n int
	if err := t.pool.QueryRow(ctx, `
SELECT count(DISTINCT lower(owner_id)) FROM build_gateway_direct_passes p
 WHERE workspace_id = $1 AND ended_at > $2 AND `+withoutReceipts+` AND lower(owner_id) <> lower($3)
   AND NOT EXISTS (SELECT FROM build_gateway_direct_passes o WHERE o.workspace_id = $1 AND o.expires_at > $2 AND lower(o.ordered_by) = lower(p.owner_id))`,
		workspace, t.now().Add(-missingFor), asks).Scan(&n); err != nil {
		return false, fmt.Errorf("direct: receipts that are missing: %w", err)
	}
	return n >= missingOwners, nil
}

// misses is how often a computer has missed receipts in the last day.
type misses struct {
	here    int // of the workspace that asks
	allOver int // of so many workspaces
}

// misses returns it for each of these computers that has missed any.
func (t *Table) misses(ctx context.Context, workspace string, providers []string) (map[string]misses, error) {
	rows, err := t.pool.Query(ctx, `
SELECT provider_id, count(*) FILTER (WHERE workspace_id = $1), count(DISTINCT workspace_id) FROM build_gateway_direct_passes
 WHERE provider_id = ANY ($2) AND ended_at > $3 AND `+withoutReceipts+` GROUP BY 1`, workspace, providers, t.now().Add(-missingFor))
	if err != nil {
		return nil, fmt.Errorf("direct: computers that miss receipts: %w", err)
	}
	all := map[string]misses{}
	var provider string
	var m misses
	if _, err := pgx.ForEachRow(rows, []any{&provider, &m.here, &m.allOver}, func() error { all[provider] = m; return nil }); err != nil {
		return nil, fmt.Errorf("direct: computers that miss receipts: %w", err)
	}
	return all, nil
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

// before is what a key has had: the computers of the passes in not, and of the door with signs the runs that it has a pass
// to now, the one that is over first before the others, and what it owes at each.
func (t *Table) before(ctx context.Context, workspace, key, kind string, not []string, signs [32]byte) (without map[string]bool, runs []string, owes map[string]int64, err error) {
	if not == nil {
		not = []string{} // nil would be NULL, and nothing is equal to that
	}
	rows, err := t.pool.Query(ctx, `
SELECT jti = ANY ($4), provider_id, run_id, signs = $5 AND expires_at > $6, expires_at, CASE WHEN signs = $5 THEN `+owed("$6")+` ELSE 0 END
  FROM build_gateway_direct_passes WHERE workspace_id = $1 AND key_name = $2 AND kind = $3 AND (jti = ANY ($4) OR signs = $5 AND expires_at > $7)`,
		workspace, key, kind, not, signs[:], t.now(), t.now().Add(-missingFor))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("direct: passes of before: %w", err)
	}
	without, owes = map[string]bool{}, map[string]int64{}
	last := map[string]time.Time{}
	var left, has bool
	var provider, run string
	var expires time.Time
	var owed int64
	if _, err := pgx.ForEachRow(rows, []any{&left, &provider, &run, &has, &expires, &owed}, func() error {
		owes[run] += owed
		if left {
			without[provider] = true
		}
		if has && expires.After(last[run]) {
			last[run] = expires
		}
		return nil
	}); err != nil {
		return nil, nil, nil, fmt.Errorf("direct: passes of before: %w", err)
	}
	runs = slices.SortedFunc(maps.Keys(last), func(a, b string) int {
		if c := last[a].Compare(last[b]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return without, runs, owes, nil
}

// standing is a pass as the computer finds it that hands in a receipt.
type standing struct {
	signs [32]byte
	most  int64
}

// of returns the passes to this computer among these.
func (t *Table) of(ctx context.Context, provider string, jtis []string) (map[string]standing, error) {
	rows, err := t.pool.Query(ctx, `SELECT jti, signs, most FROM build_gateway_direct_passes
 WHERE jti = ANY ($1) AND provider_id = $2 AND NOT own AND most IS NOT NULL`, jtis, provider)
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
