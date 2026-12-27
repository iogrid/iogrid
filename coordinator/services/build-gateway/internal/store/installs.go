package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
)

// The tables of the module install (ADR 0005). Whoever locks more than one row takes them in
// this order: link, maker, file, installation.

// installSchema is a part of EnsureSchema.
const installSchema = `
-- The files for iPhones, each made out of one result of a build. They are not in
-- build_gateway_files: a pod of the release before would take them there for what a stopped
-- transfer has left, and delete them. bytes is also the room that is kept for a file while it
-- is being made. bundle_id is an install.AppKey, and empty until the app was looked at. rights
-- can be some 100 KB long and is read only by who shows it. 'stopping' is one that its maker has
-- taken back while it was being made: whoever is at work on it deletes it. A row that is gone and
-- has no bytes has no object any more, and says for a moment why.
CREATE TABLE IF NOT EXISTS build_gateway_install_files (
    id              TEXT PRIMARY KEY,
    build_id        TEXT NOT NULL,
    result          TEXT NOT NULL,
    result_sha256   TEXT NOT NULL,
    workspace_id    TEXT NOT NULL,
    provider_id     TEXT NOT NULL,
    attempt_id      TEXT NOT NULL,
    state           TEXT NOT NULL CHECK (state IN ('making', 'stopping', 'ready', 'refused', 'gone')),
    bytes           BIGINT NOT NULL,
    sha256          TEXT NOT NULL DEFAULT '',
    bundle_id       TEXT NOT NULL DEFAULT '',
    facts           JSONB NOT NULL,
    rights          JSONB,
    -- Kept for what the Mac will say about the build with a signature of its own.
    statement       JSONB,
    refusal_code    TEXT NOT NULL DEFAULT '',
    refusal_detail  TEXT NOT NULL DEFAULT '',
    made_at         TIMESTAMPTZ NOT NULL,
    touched_at      TIMESTAMPTZ NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_build_gateway_install_files_one
    ON build_gateway_install_files (build_id, result) WHERE state <> 'gone';
CREATE INDEX IF NOT EXISTS idx_build_gateway_install_files_app ON build_gateway_install_files (workspace_id, bundle_id);
-- Until when it stays although no link needs it: an app for Android that its maker has signed.
ALTER TABLE build_gateway_install_files ADD COLUMN IF NOT EXISTS keep_until TIMESTAMPTZ;

-- mark is what an iPhone knows a maker by, the same for ever. It opens nothing, and it is no
-- hash because it has to be given out again.
CREATE TABLE IF NOT EXISTS build_gateway_makers (
    workspace_id  TEXT PRIMARY KEY,
    mark          TEXT NOT NULL UNIQUE,
    created_at    TIMESTAMPTZ NOT NULL
);

-- A row stays long after its end, so that an old link says what it is. id is what its maker
-- calls it by. ended_at and end_reason are for a link that ended before its time, unused.
CREATE TABLE IF NOT EXISTS build_gateway_install_links (
    reference_hash  BYTEA PRIMARY KEY,
    id              TEXT NOT NULL UNIQUE,
    kind            TEXT NOT NULL CHECK (kind IN ('own', 'invitation')),
    maker_id        TEXT NOT NULL REFERENCES build_gateway_makers (workspace_id) ON DELETE CASCADE,
    build_id        TEXT NOT NULL,
    file_id         TEXT REFERENCES build_gateway_install_files (id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,
    redeemed_at     TIMESTAMPTZ,
    ended_at        TIMESTAMPTZ,
    end_reason      TEXT CHECK (end_reason IN ('replaced', 'withdrawn'))
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_install_links_build ON build_gateway_install_links (build_id, created_at);
CREATE INDEX IF NOT EXISTS idx_build_gateway_install_links_file ON build_gateway_install_links (file_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_install_links_maker ON build_gateway_install_links (maker_id, created_at);
CREATE INDEX IF NOT EXISTS idx_build_gateway_install_links_end ON build_gateway_install_links (expires_at);

-- Nothing here says whose iPhone it is, or which. bundle_id is in small letters.
CREATE TABLE IF NOT EXISTS build_gateway_installations (
    key_hash      BYTEA PRIMARY KEY,
    kind          TEXT NOT NULL CHECK (kind IN ('own', 'invitation')),
    maker_id      TEXT NOT NULL REFERENCES build_gateway_makers (workspace_id) ON DELETE CASCADE,
    bundle_id     TEXT NOT NULL,
    file_id       TEXT REFERENCES build_gateway_install_files (id) ON DELETE SET NULL,
    link_id       TEXT,
    created_at    TIMESTAMPTZ NOT NULL,
    last_seen_at  TIMESTAMPTZ NOT NULL,
    ended_at      TIMESTAMPTZ,
    end_reason    TEXT CHECK (end_reason IN ('replaced', 'withdrawn'))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_build_gateway_installations_own
    ON build_gateway_installations (maker_id, bundle_id) WHERE kind = 'own' AND ended_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_build_gateway_installations_file ON build_gateway_installations (file_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_installations_link ON build_gateway_installations (link_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_installations_seen ON build_gateway_installations (last_seen_at);

-- The addresses from which a browser fetches an app for Android, each for some minutes.
CREATE TABLE IF NOT EXISTS build_gateway_install_addresses (
    address_hash    BYTEA PRIMARY KEY,
    reference_hash  BYTEA NOT NULL REFERENCES build_gateway_install_links (reference_hash) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_install_addresses_link ON build_gateway_install_addresses (reference_hash);

-- What the newest version of an app for Android was signed with. A phone takes a new version only
-- with the same certificate, so its maker hears of another one. app is an install.AppKey.
CREATE TABLE IF NOT EXISTS build_gateway_app_certificates (
    workspace_id  TEXT NOT NULL,
    app           TEXT NOT NULL,
    sha256        TEXT NOT NULL,
    seen_at       TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (workspace_id, app)
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_app_certificates_seen ON build_gateway_app_certificates (seen_at);
`

var _ install.Store = (*Postgres)(nil)

// fileColumns leaves out the rights: this is read for every look at a link.
const fileColumns = `f.id, f.workspace_id, f.build_id, f.result, f.result_sha256, f.provider_id, f.attempt_id,
       f.state, f.bytes, f.sha256, f.facts, f.refusal_code, f.refusal_detail, f.made_at`

func scanFile(row pgx.CollectableRow) (*install.File, error) {
	var f install.File
	var refusal archive.Problem
	err := row.Scan(&f.ID, &f.WorkspaceID, &f.BuildID, &f.Result, &f.ResultSHA256, &f.ProviderID, &f.AttemptID,
		&f.State, &f.Bytes, &f.SHA256, &f.Facts, &refusal.Code, &refusal.Detail, &f.MadeAt)
	if refusal.Code != "" {
		f.Refusal = &refusal
	}
	return &f, err
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// files returns what the condition holds for.
func files(ctx context.Context, q querier, where string, args ...any) ([]*install.File, error) {
	rows, err := q.Query(ctx, `SELECT `+fileColumns+` FROM build_gateway_install_files f WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanFile)
}

// one returns ErrNoFile if there is none.
func oneFile(ctx context.Context, q querier, where string, args ...any) (*install.File, error) {
	fs, err := files(ctx, q, where, args...)
	if err != nil {
		return nil, err
	}
	if len(fs) == 0 {
		return nil, install.ErrNoFile
	}
	return fs[0], nil
}

// failed names the step that failed. Errors that the caller goes by stay as they are.
func failed(what string, err error) error {
	for _, known := range []error{install.ErrNoFile, install.ErrBusy, install.ErrTooMuchStored, install.ErrStoreFull, install.ErrTooManyLinks,
		install.ErrLinkUnknown, install.ErrLinkUsed, install.ErrLinkExpired, install.ErrLinkReplaced, install.ErrLinkWithdrawn, install.ErrKeyUnknown,
		install.ErrReplaced, install.ErrWithdrawn} {
		if errors.Is(err, known) {
			return err
		}
	}
	if err != nil {
		return fmt.Errorf("install: %s: %w", what, err)
	}
	return nil
}

// lockRoom lets one transaction at a time decide about the room in the object store. Reserve of
// the builds takes the same lock: both count all that is kept.
func lockRoom(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-files', 0))`)
	return err
}

// Begin implements install.Store.
func (s *Postgres) Begin(ctx context.Context, f *install.File, silentSince time.Time) (stored *install.File, created bool, err error) {
	facts, err := json.Marshal(f.Facts)
	if err != nil {
		return nil, false, failed("begin a file", err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Two requests at the same moment would else both find that the maker has none.
		if err := lockRoom(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE build_gateway_install_files SET state = 'gone' WHERE state IN ('making', 'stopping') AND touched_at < $1 AND workspace_id = $2`,
			silentSince, f.WorkspaceID); err != nil {
			return err
		}
		stored, err = oneFile(ctx, tx, `f.build_id = $1 AND f.result = $2 AND f.state NOT IN ('stopping', 'gone')`, f.BuildID, f.Result)
		if !errors.Is(err, install.ErrNoFile) {
			return err
		}
		var busy bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM build_gateway_install_files WHERE workspace_id = $1 AND state IN ('making', 'stopping'))`, f.WorkspaceID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return install.ErrBusy
		}
		stored, created = f, true
		_, err = tx.Exec(ctx, `
INSERT INTO build_gateway_install_files
       (id, build_id, result, result_sha256, workspace_id, provider_id, attempt_id, state, bytes, facts, made_at, touched_at, keep_until)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'making', $8, $9, $10, $10, $11)`,
			f.ID, f.BuildID, f.Result, f.ResultSHA256, f.WorkspaceID, f.ProviderID, f.AttemptID, f.Bytes, facts, f.MadeAt, orNull(f.KeepUntil))
		return err
	})
	if err != nil {
		return nil, false, failed("begin a file", err)
	}
	return stored, created, nil
}

func orNull(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// KeepRoom implements install.Store.
func (s *Postgres) KeepRoom(ctx context.Context, id, app string, bytes int64, may func(install.Usage) error) error {
	return failed("keep room", pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockRoom(ctx, tx); err != nil {
			return err
		}
		var maker string
		err := tx.QueryRow(ctx, `
UPDATE build_gateway_install_files SET bundle_id = $2, bytes = $3, touched_at = $4 WHERE id = $1 AND state = 'making' RETURNING workspace_id`,
			id, app, bytes, s.now()).Scan(&maker)
		if errors.Is(err, pgx.ErrNoRows) {
			return install.ErrNoFile
		}
		if err != nil {
			return err
		}
		// What is given up and still there counts in full: the room is free when it is deleted.
		rows, err := tx.Query(ctx, `
SELECT workspace_id, sum(bytes)::bigint
  FROM (SELECT workspace_id, max(bytes) AS bytes FROM build_gateway_install_files WHERE state NOT IN ('stopping', 'gone')
         GROUP BY workspace_id, CASE bundle_id WHEN '' THEN id ELSE bundle_id END
        UNION ALL SELECT workspace_id, bytes FROM build_gateway_install_files WHERE state IN ('stopping', 'gone')) AS each_app
 GROUP BY workspace_id`)
		if err != nil {
			return err
		}
		var u install.Usage
		var whose string
		var kept int64
		if _, err := pgx.ForEachRow(rows, []any{&whose, &kept}, func() error {
			if whose == maker {
				u.Customer = kept
			} else {
				u.Others = append(u.Others, kept)
			}
			return nil
		}); err != nil {
			return err
		}
		all, err := usage(ctx, tx, "", noFile)
		if err != nil {
			return err
		}
		u.All = all.All
		return may(u)
	}))
}

// TouchFile implements install.Store.
func (s *Postgres) TouchFile(ctx context.Context, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE build_gateway_install_files SET touched_at = $2 WHERE id = $1 AND state = 'making'`, id, s.now())
	return tag.RowsAffected() == 1, failed("touch a file", err)
}

// Finish implements install.Store.
func (s *Postgres) Finish(ctx context.Context, f *install.File, r install.Rights) (kept bool, gone []string, err error) {
	facts, err := json.Marshal(f.Facts)
	if err != nil {
		return false, nil, failed("finish a file", err)
	}
	rights, err := json.Marshal(r)
	if err != nil {
		return false, nil, failed("finish a file", err)
	}
	var refusal archive.Problem
	if f.Refusal != nil {
		refusal = *f.Refusal
	}
	now := s.now()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if f.State == install.Ready {
			// Those before it, of the same app of the same maker, or made of the same result.
			const before = `
SELECT o.id FROM build_gateway_install_files o JOIN build_gateway_install_files f ON o.workspace_id = f.workspace_id
   AND (o.bundle_id = f.bundle_id OR o.build_id = f.build_id AND o.result = $3)
 WHERE f.id = $2 AND f.state = 'making' AND o.id <> f.id AND o.state = 'ready'`
			if err := endLinks(ctx, tx, install.Replaced, now, `file_id IN (`+before+`)`, f.ID, f.Result); err != nil {
				return err
			}
			if err := lockMaker(ctx, tx, f.WorkspaceID); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `
UPDATE build_gateway_install_files f SET state = 'gone', refusal_code = 'replaced' WHERE id IN (`+before+`) AND `+notNeeded+` RETURNING id`, now, f.ID, f.Result)
			if err != nil {
				return err
			}
			if gone, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
				return err
			}
			// A word about the same result from before its maker had signed it.
			if _, err := tx.Exec(ctx, `
UPDATE build_gateway_install_files SET state = 'gone' WHERE build_id = $1 AND result = $2 AND id <> $3 AND state = 'refused'`, f.BuildID, f.Result, f.ID); err != nil {
				return err
			}
			if a := f.Facts.Android; a != nil {
				app, _ := install.AppKey(f.Platform(), f.Facts.App.BundleID)
				if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_app_certificates (workspace_id, app, sha256, seen_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (workspace_id, app) DO UPDATE SET sha256 = excluded.sha256, seen_at = excluded.seen_at`, f.WorkspaceID, app, a.Certificate, now); err != nil {
					return err
				}
			}
		}
		tag, err := tx.Exec(ctx, `
UPDATE build_gateway_install_files
   SET state = $2, bytes = $3, sha256 = $4, facts = $5, rights = $6, refusal_code = $7, refusal_detail = $8, made_at = $9, touched_at = $9, result = $10
 WHERE id = $1 AND state = 'making'`,
			f.ID, string(f.State), f.Bytes, f.SHA256, facts, rights, refusal.Code, strings.ToValidUTF8(strings.ReplaceAll(refusal.Detail, "\x00", ""), "?"), now, f.Result)
		if err == nil && tag.RowsAffected() == 0 {
			err = install.ErrNoFile // and the ones before it stay as they are
		}
		return err
	})
	if errors.Is(err, install.ErrNoFile) {
		return false, nil, nil
	}
	return err == nil, gone, failed("finish a file", err)
}

// endLinks ends the links that can still be used and for which the condition holds. $1 is the
// time, $2 and more are args. It locks them one after the other in the same order as every
// other call, or two calls could wait for each other.
func endLinks(ctx context.Context, tx pgx.Tx, why install.End, at time.Time, where string, args ...any) error {
	_, err := tx.Exec(ctx, `
WITH picked AS (SELECT reference_hash FROM build_gateway_install_links
                 WHERE redeemed_at IS NULL AND ended_at IS NULL AND expires_at > $1 AND `+where+` ORDER BY reference_hash FOR UPDATE)
UPDATE build_gateway_install_links l SET ended_at = $1, end_reason = '`+string(why)+`' FROM picked WHERE l.reference_hash = picked.reference_hash`,
		append([]any{at}, args...)...)
	return err
}

// lockMaker lets one transaction at a time change the installations of a maker. There is no
// row before the first link, and then nothing to change.
func lockMaker(ctx context.Context, tx pgx.Tx, makerID string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM build_gateway_makers WHERE workspace_id = $1 FOR UPDATE`, makerID)
	return err
}

// Certificate implements install.Store.
func (s *Postgres) Certificate(ctx context.Context, makerID, app string) (sum string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT sha256 FROM build_gateway_app_certificates WHERE workspace_id = $1 AND app = $2`, makerID, app).Scan(&sum)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return sum, failed("read the certificate of an app", err)
}

// AddAddress implements install.Store. The lock on the link lets one address after the other be
// counted.
func (s *Postgres) AddAddress(ctx context.Context, link, address install.Hash, at, until time.Time, most int) error {
	return failed("add an address", pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var used, over bool
		var end install.End
		var fileID *string
		err := tx.QueryRow(ctx, `
SELECT redeemed_at IS NOT NULL, expires_at <= $2, COALESCE(end_reason, ''), file_id FROM build_gateway_install_links WHERE reference_hash = $1 FOR UPDATE`,
			link[:], at).Scan(&used, &over, &end, &fileID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return install.ErrLinkUnknown
		case err != nil:
			return err
		case used:
			return install.ErrLinkUsed
		case end != "":
			return end.Link()
		case over, fileID == nil:
			return install.ErrLinkExpired
		}
		if _, err := oneFile(ctx, tx, `f.id = $1 AND f.state = 'ready' FOR SHARE`, *fileID); errors.Is(err, install.ErrNoFile) {
			return install.ErrLinkExpired
		} else if err != nil {
			return err
		}
		var given int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM build_gateway_install_addresses WHERE reference_hash = $1`, link[:]).Scan(&given); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_install_addresses (address_hash, reference_hash, created_at, expires_at) VALUES ($1, $2, $3, $4)`, address[:], link[:], at, until); err != nil {
			return err
		}
		if given+1 < most {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE build_gateway_install_links SET redeemed_at = $2 WHERE reference_hash = $1`, link[:], at)
		return err
	}))
}

// Address implements install.Store.
func (s *Postgres) Address(ctx context.Context, address install.Hash, at time.Time) (*install.File, error) {
	var over bool
	var end install.End
	var fileID *string
	err := s.pool.QueryRow(ctx, `
SELECT a.expires_at <= $2, COALESCE(l.end_reason, ''), l.file_id
  FROM build_gateway_install_addresses a JOIN build_gateway_install_links l ON l.reference_hash = a.reference_hash WHERE a.address_hash = $1`, address[:], at).
		Scan(&over, &end, &fileID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, install.ErrLinkUnknown
	case err != nil:
		return nil, failed("read an address", err)
	case end != "":
		return nil, end.Link()
	case over, fileID == nil:
		return nil, install.ErrLinkExpired
	}
	f, err := oneFile(ctx, s.pool, `f.id = $1 AND f.state = 'ready'`, *fileID)
	if errors.Is(err, install.ErrNoFile) {
		return nil, install.ErrLinkExpired
	}
	return f, failed("read the file of an address", err)
}

// Rights implements install.Store.
func (s *Postgres) Rights(ctx context.Context, id string) (r install.Rights, err error) {
	err = s.pool.QueryRow(ctx, `SELECT rights FROM build_gateway_install_files WHERE id = $1 AND state = 'ready'`, id).Scan(&r)
	if errors.Is(err, pgx.ErrNoRows) {
		err = install.ErrNoFile
	}
	return r, failed("read the rights of an app", err)
}

// Largest implements install.Store.
func (s *Postgres) Largest(ctx context.Context, makerID string, most int) ([]*install.File, error) {
	fs, err := files(ctx, s.pool, `f.workspace_id = $1 AND f.state = 'ready' ORDER BY f.bytes DESC, f.id LIMIT $2`, makerID, most)
	return fs, failed("find the largest files", err)
}

// File implements install.Store.
func (s *Postgres) File(ctx context.Context, id string) (*install.File, error) {
	f, err := oneFile(ctx, s.pool, `f.id = $1`, id)
	return f, failed("read a file", err)
}

// ReadyFiles implements install.Store.
func (s *Postgres) ReadyFiles(ctx context.Context, buildID string) ([]*install.File, error) {
	fs, err := files(ctx, s.pool, `f.build_id = $1 AND f.state = 'ready'`, buildID)
	return fs, failed("read the files of a build", err)
}

// AddLink implements install.Store. The lock on the file keeps Collect away from it until the
// link is there to be seen.
func (s *Postgres) AddLink(ctx context.Context, l install.Link, fileID string, mark install.Secret, most int) error {
	return failed("add a link", pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('build-open:' || $1::text, 0))`, l.MakerID); err != nil {
			return err
		}
		if err := mayBegin(ctx, tx, l.MakerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_makers (workspace_id, mark, created_at) VALUES ($1, $2, $3) ON CONFLICT (workspace_id) DO NOTHING`,
			l.MakerID, mark.Reveal(), l.CreatedAt); err != nil {
			return err
		}
		// One new link of a maker at a time, or two of them would both be the last.
		if err := lockMaker(ctx, tx, l.MakerID); err != nil {
			return err
		}
		var made int
		if err := tx.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_install_links WHERE maker_id = $1 AND created_at > $2`,
			l.MakerID, l.CreatedAt.Add(-24*time.Hour)).Scan(&made); err != nil {
			return err
		}
		if made >= most {
			return install.ErrTooManyLinks
		}
		if _, err := oneFile(ctx, tx, `f.id = $1 AND f.state = 'ready' FOR SHARE`, fileID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_install_links (reference_hash, id, kind, maker_id, build_id, file_id, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			l.Hash[:], l.ID, l.Kind, l.MakerID, l.BuildID, fileID, l.CreatedAt, l.ExpiresAt)
		return err
	}))
}

// Link implements install.Store.
func (s *Postgres) Link(ctx context.Context, h install.Hash) (*install.Link, error) {
	l := install.Link{Hash: h}
	var fileID *string
	err := s.pool.QueryRow(ctx, `
SELECT id, kind, maker_id, build_id, file_id, created_at, expires_at, redeemed_at, COALESCE(end_reason, '')
  FROM build_gateway_install_links WHERE reference_hash = $1`, h[:]).
		Scan(&l.ID, &l.Kind, &l.MakerID, &l.BuildID, &fileID, &l.CreatedAt, &l.ExpiresAt, &l.RedeemedAt, &l.End)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, install.ErrLinkUnknown
	}
	if err == nil && fileID != nil {
		if l.File, err = oneFile(ctx, s.pool, `f.id = $1`, *fileID); errors.Is(err, install.ErrNoFile) {
			err = nil // deleted between the two
		}
	}
	if err != nil {
		return nil, failed("read a link", err)
	}
	return &l, nil
}

// Links implements install.Store.
func (s *Postgres) Links(ctx context.Context, makerID, buildID string, at time.Time, most int) ([]install.LinkState, error) {
	rows, err := s.pool.Query(ctx, `
SELECT l.id, CASE WHEN l.redeemed_at IS NOT NULL THEN CASE WHEN i.ended_at IS NOT NULL THEN i.end_reason WHEN i.key_hash IS NOT NULL THEN 'installed' ELSE 'used' END
                  WHEN l.end_reason IS NOT NULL THEN l.end_reason WHEN l.expires_at <= $3 THEN 'expired' ELSE 'open' END,
       l.created_at, l.expires_at, l.redeemed_at
  FROM build_gateway_install_links l LEFT JOIN build_gateway_installations i ON i.link_id = l.id
 WHERE l.maker_id = $1 AND l.build_id = $2 ORDER BY l.created_at DESC, l.id LIMIT $4`, makerID, buildID, at, most)
	if err != nil {
		return nil, failed("list the links of a build", err)
	}
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[install.LinkState])
	return links, failed("list the links of a build", err)
}

// WithdrawLink implements install.Store. If the link is being used at this moment, the first
// statement waits until that is over, and the installation is there to be ended.
func (s *Postgres) WithdrawLink(ctx context.Context, makerID, buildID, id string, at time.Time) error {
	return failed("withdraw a link", pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
SELECT 1 FROM build_gateway_install_links WHERE id = $1 AND maker_id = $2 AND build_id = $3 FOR UPDATE`, id, makerID, buildID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return install.ErrLinkUnknown
		}
		if err := endLinks(ctx, tx, install.Withdrawn, at, `id = $2`, id); err != nil {
			return err
		}
		// A link that has given out all its addresses has no end, so these end by themselves.
		if _, err := tx.Exec(ctx, `
UPDATE build_gateway_install_addresses SET expires_at = $2
 WHERE expires_at > $2 AND reference_hash IN (SELECT reference_hash FROM build_gateway_install_links WHERE id = $1)`, id, at); err != nil {
			return err
		}
		if err := lockMaker(ctx, tx, makerID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE build_gateway_installations SET ended_at = $2, end_reason = 'withdrawn' WHERE link_id = $1 AND ended_at IS NULL`, id, at)
		return err
	}))
}

// WithdrawFiles implements install.Store.
func (s *Postgres) WithdrawFiles(ctx context.Context, makerID, buildID, result string, at time.Time) (install.TakenBack, error) {
	var b install.TakenBack
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		const these = `
SELECT id FROM build_gateway_install_files WHERE workspace_id = $2 AND build_id = $3 AND ($4 = '' OR result = $4)`
		if err := endLinks(ctx, tx, install.Withdrawn, at, `file_id IN (`+these+`)`, makerID, buildID, result); err != nil {
			return err
		}
		if err := lockMaker(ctx, tx, makerID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM build_gateway_install_files WHERE workspace_id = $1 AND build_id = $2 AND ($3 = '' OR result = $3))`,
			makerID, buildID, result).Scan(&b.Known); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
UPDATE build_gateway_install_files SET state = CASE state WHEN 'making' THEN 'stopping' ELSE 'gone' END, refusal_code = 'withdrawn'
 WHERE workspace_id = $1 AND build_id = $2 AND ($3 = '' OR result = $3) AND state IN ('making', 'ready')
RETURNING id, state`, makerID, buildID, result)
		if err != nil {
			return err
		}
		var id, state string
		if _, err := pgx.ForEachRow(rows, []any{&id, &state}, func() error {
			if state == string(install.Gone) {
				b.Gone = append(b.Gone, id)
			} else {
				b.Stopping = append(b.Stopping, id)
			}
			return nil
		}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE build_gateway_installations SET ended_at = $2, end_reason = 'withdrawn' WHERE file_id = ANY($1) AND ended_at IS NULL`, b.Gone, at)
		return err
	})
	if err != nil {
		return install.TakenBack{}, failed("withdraw the files of a build", err)
	}
	return b, nil
}

// Redeem implements install.Store. Whether a link is still good is decided by the first
// statement alone: of several at the same moment, the others wait for its row and then find
// it used.
func (s *Postgres) Redeem(ctx context.Context, link, key install.Hash, at time.Time) (*install.Link, install.Secret, error) {
	l := &install.Link{Hash: link, RedeemedAt: &at}
	var mark install.Secret
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var fileID *string
		err := tx.QueryRow(ctx, `
UPDATE build_gateway_install_links SET redeemed_at = $2
 WHERE reference_hash = $1 AND redeemed_at IS NULL AND ended_at IS NULL AND expires_at > $2
RETURNING id, kind, maker_id, build_id, file_id, created_at, expires_at`, link[:], at).
			Scan(&l.ID, &l.Kind, &l.MakerID, &l.BuildID, &fileID, &l.CreatedAt, &l.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			var used bool
			var end install.End
			err := tx.QueryRow(ctx, `
SELECT redeemed_at IS NOT NULL, COALESCE(end_reason, '') FROM build_gateway_install_links WHERE reference_hash = $1`, link[:]).Scan(&used, &end)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				return install.ErrLinkUnknown
			case err != nil:
				return err
			case used:
				l, mark, err = usedFor(ctx, tx, link, key)
				return err
			case end == install.Withdrawn:
				return install.ErrLinkWithdrawn
			case end == install.Replaced:
				return install.ErrLinkReplaced
			}
			return install.ErrLinkExpired
		}
		if err != nil {
			return err
		}
		// One installation of a maker at a time: two links for one app would else end the
		// same old one and both add a new one. The unique index is the fence behind this.
		var text string
		if err := tx.QueryRow(ctx, `SELECT mark FROM build_gateway_makers WHERE workspace_id = $1 FOR UPDATE`, l.MakerID).Scan(&text); err != nil {
			return err
		}
		if mark, err = markOf(text); err != nil {
			return err
		}
		if fileID == nil {
			return install.ErrLinkExpired // and the link is not used up
		}
		if l.File, err = oneFile(ctx, tx, `f.id = $1 AND f.state = 'ready' FOR SHARE`, *fileID); errors.Is(err, install.ErrNoFile) {
			return install.ErrLinkExpired
		} else if err != nil {
			return err
		}
		bundleID, _ := install.AppKey(l.File.Platform(), l.File.Facts.App.BundleID)
		if l.Kind == install.KindOwn {
			if _, err := tx.Exec(ctx, `
UPDATE build_gateway_installations SET ended_at = $3, end_reason = 'replaced'
 WHERE maker_id = $1 AND bundle_id = $2 AND kind = 'own' AND ended_at IS NULL`, l.MakerID, bundleID, at); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
INSERT INTO build_gateway_installations (key_hash, kind, maker_id, bundle_id, file_id, link_id, created_at, last_seen_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
			key[:], l.Kind, l.MakerID, bundleID, l.File.ID, l.ID, at)
		return err
	})
	if err != nil {
		return nil, install.Secret{}, failed("use a link", err)
	}
	return l, mark, nil
}

// usedFor returns what the use of a link gave to this key, for a helper that asks again because it
// has got no answer. ErrLinkUsed if the link was used for another key.
func usedFor(ctx context.Context, tx pgx.Tx, link, key install.Hash) (*install.Link, install.Secret, error) {
	l := &install.Link{Hash: link}
	var fileID, text string
	var end install.End
	err := tx.QueryRow(ctx, `
SELECT l.id, l.kind, l.maker_id, l.build_id, l.created_at, l.expires_at, l.redeemed_at, COALESCE(i.file_id, ''), COALESCE(i.end_reason, ''), m.mark
  FROM build_gateway_install_links l
  JOIN build_gateway_installations i ON i.link_id = l.id AND i.key_hash = $2
  JOIN build_gateway_makers m ON m.workspace_id = l.maker_id
 WHERE l.reference_hash = $1`, link[:], key[:]).
		Scan(&l.ID, &l.Kind, &l.MakerID, &l.BuildID, &l.CreatedAt, &l.ExpiresAt, &l.RedeemedAt, &fileID, &end, &text)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, install.Secret{}, install.ErrLinkUsed
	case err != nil:
		return nil, install.Secret{}, err
	case end == install.Withdrawn:
		return nil, install.Secret{}, install.ErrWithdrawn
	case end != "":
		return nil, install.Secret{}, install.ErrReplaced
	}
	if l.File, err = oneFile(ctx, tx, `f.id = $1`, fileID); err != nil {
		return nil, install.Secret{}, err
	}
	mark, err := markOf(text)
	return l, mark, err
}

func markOf(text string) (install.Secret, error) {
	mark, ok := install.ParseSecret(text)
	if !ok {
		return mark, errors.New("the mark of a maker is damaged")
	}
	return mark, nil
}

// Installation implements install.Store. The sign of life is written down once a day at most:
// more would say when somebody uses the iPhone.
func (s *Postgres) Installation(ctx context.Context, key install.Hash, at time.Time) (*install.Installation, error) {
	var in install.Installation
	var fileID *string
	err := s.pool.QueryRow(ctx, `
SELECT kind, file_id, last_seen_at, CASE WHEN ended_at IS NOT NULL THEN end_reason ELSE '' END FROM build_gateway_installations WHERE key_hash = $1`, key[:]).
		Scan(&in.Kind, &fileID, &in.SeenAt, &in.End)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, install.ErrKeyUnknown
	}
	if err == nil && in.End == "" && at.Sub(in.SeenAt) > 24*time.Hour {
		in.SeenAt = at
		var tag pgconn.CommandTag
		tag, err = s.pool.Exec(ctx, `UPDATE build_gateway_installations SET last_seen_at = $2 WHERE key_hash = $1`, key[:], at)
		if err == nil && tag.RowsAffected() == 0 {
			return nil, install.ErrKeyUnknown // removed or forgotten since we have read it
		}
	}
	if err == nil && fileID != nil {
		if in.File, err = oneFile(ctx, s.pool, `f.id = $1`, *fileID); errors.Is(err, install.ErrNoFile) {
			err = nil
		}
	}
	if err != nil {
		return nil, failed("read an installation", err)
	}
	return &in, nil
}

// Remove implements install.Store. This locks the one row and nothing after it, so it fits any
// order of locks.
func (s *Postgres) Remove(ctx context.Context, key install.Hash) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_installations WHERE key_hash = $1`, key[:])
	return failed("remove an installation", err)
}

// notNeeded holds for a file at $1 that neither a link that can still be used nor an
// installation that goes on is for.
const notNeeded = `state = 'ready'
   AND NOT EXISTS (SELECT 1 FROM build_gateway_install_links l WHERE l.file_id = f.id AND l.redeemed_at IS NULL AND l.ended_at IS NULL AND l.expires_at > $1)
   AND NOT EXISTS (SELECT 1 FROM build_gateway_installations i WHERE i.file_id = f.id AND i.ended_at IS NULL)`

// notWaitedFor holds for a file at $1 that nobody is fetching, and that its maker has not signed
// lately. A newer version takes the place of such a file all the same.
const notWaitedFor = `(f.keep_until IS NULL OR f.keep_until <= $1)
   AND NOT EXISTS (SELECT 1 FROM build_gateway_install_addresses a JOIN build_gateway_install_links l ON l.reference_hash = a.reference_hash
                    WHERE l.file_id = f.id AND a.expires_at > $1)`

// Collect implements install.Store.
func (s *Postgres) Collect(ctx context.Context, at time.Time, most int) ([]string, error) {
	silentSince, refusedBefore, madeBefore := install.CollectTimes(at)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
UPDATE build_gateway_install_files SET state = 'gone'
 WHERE state IN ('making', 'stopping') AND touched_at < $1 OR state = 'refused' AND touched_at < $2`, silentSince, refusedBefore); err != nil {
			return err
		}
		// First the locks, then the decision: a statement sees only what was there when it
		// began, and a link that was added while the first one waited has to count.
		rows, err := tx.Query(ctx, `
SELECT f.id FROM build_gateway_install_files f WHERE made_at < $2 AND `+notNeeded+` AND `+notWaitedFor+` FOR UPDATE SKIP LOCKED`, at, madeBefore)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE build_gateway_install_files f SET state = 'gone' WHERE id = ANY($2) AND `+notNeeded+` AND `+notWaitedFor, at, ids)
		return err
	})
	if err != nil {
		return nil, failed("find the files that nobody needs", err)
	}
	// One of each maker, then a second one of each. By chance among those: one that cannot be
	// deleted must not stop the others.
	rows, err := s.pool.Query(ctx, `
SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY workspace_id ORDER BY random()) AS turn
                  FROM build_gateway_install_files WHERE state = 'gone' AND bytes > 0) AS theirs
 ORDER BY turn, random() LIMIT $1`, most)
	if err != nil {
		return nil, failed("find the files that nobody needs", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return ids, failed("find the files that nobody needs", err)
}

// Cleared implements install.Store.
func (s *Postgres) Cleared(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `
UPDATE build_gateway_install_files SET state = 'gone', bytes = 0, touched_at = $2 WHERE id = $1 AND state IN ('stopping', 'gone')`, id, s.now())
	return failed("mark a file as deleted", err)
}

// ofClosed holds for the rows of a workspace whose owner has deleted the account.
const ofClosed = `workspace_id IN (SELECT workspace_id FROM build_gateway_closed_workspaces)`

// Drop implements install.Store. With a file its links change as well, so they are locked first
// here too.
func (s *Postgres) Drop(ctx context.Context, before time.Time) error {
	const old = `SELECT id FROM build_gateway_install_files WHERE state = 'gone' AND bytes = 0 AND (touched_at < $1 OR ` + ofClosed + `)`
	return failed("forget the files that are deleted", pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
SELECT 1 FROM build_gateway_install_links WHERE file_id IN (`+old+`) ORDER BY reference_hash FOR UPDATE`, before); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM build_gateway_install_files WHERE id IN (`+old+` ORDER BY id FOR UPDATE SKIP LOCKED)`, before)
		return err
	}))
}

// Forget implements install.Store. The link of an installation that goes on stays with it: by it
// the maker can end the installation.
func (s *Postgres) Forget(ctx context.Context, before time.Time) error {
	if _, err := s.pool.Exec(ctx, `
DELETE FROM build_gateway_install_links WHERE reference_hash IN (
  SELECT reference_hash FROM build_gateway_install_links l WHERE expires_at < $1
     AND NOT EXISTS (SELECT 1 FROM build_gateway_installations i WHERE i.link_id = l.id AND i.ended_at IS NULL)
   ORDER BY reference_hash FOR UPDATE)`, before); err != nil {
		return failed("forget old links", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_app_certificates WHERE seen_at < $1`, before); err != nil {
		return failed("forget old certificates", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_installations WHERE last_seen_at < $1`, before); err != nil {
		return failed("forget old installations", err)
	}
	// With the maker go the links and what they have installed: the closing has ended them.
	_, err := s.pool.Exec(ctx, `
WITH certificates AS (DELETE FROM build_gateway_app_certificates WHERE `+ofClosed+`)
DELETE FROM build_gateway_makers WHERE `+ofClosed+`
   AND NOT EXISTS (SELECT 1 FROM build_gateway_installations i WHERE i.maker_id = workspace_id AND i.ended_at IS NULL)`)
	return failed("forget the makers whose accounts are deleted", err)
}
