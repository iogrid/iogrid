package demos

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// A phone that stays (package phones, ADR 0008) has a link that nobody ever sees. It says which app
// the phone has, who pays, and that the app is kept. So each opening of such a phone is a demo like
// every other, with the same order, lease, relay and ends, and Round needs to know nothing about
// it. An owned link is left out wherever the maker of links counts, lists or changes his own, and it
// never ends because of an app that does not start: its owner sees that himself, and decides.
//
// The phone is a row of package phones in the same database. What concerns both is done in one
// transaction: that is what the functions called also are for.
//
// The machine of a phone that keeps its data fetches it before the phone starts, and saves it once
// more after the end (docs/contracts/phones-v1). So its order is not cancelled at the end like every
// other: Round waits until package phones says that all is saved, Limits.SaveWithin at the most.

// saving says of a demo d that its machine may still save the data of its phone. $1 is Limits.SaveWithin.
const saving = `(d.status = 'ended' AND d.saves AND NOT d.order_done AND d.ended_at > now() - $1::interval)`

// CreateOwned makes such a link to the app that a build returned, and does also with it. KeepApp comes
// next: until then the app is deleted with its build.
func (s *Service) CreateOwned(ctx context.Context, owner auth.Identity, buildID, artifact string, also func(pgx.Tx, *Link) error) (*Link, error) {
	if !s.on {
		return nil, ErrOff
	}
	b, found, app, err := s.appOf(ctx, owner.WorkspaceID, buildID, artifact, func(*builds.Build) error { return nil })
	if err != nil {
		return nil, err
	}
	l := &Link{BuildID: b.ID, Artifact: found.Name, App: app.name, Platform: b.Platform}
	return s.insertOwned(ctx, owner, l, func(tx pgx.Tx) error {
		return insertApp(ctx, tx, l.ID, OwnedApp{ID: l.ID, App: l.App, BuildID: b.ID, Artifact: l.Artifact, Bytes: found.SizeBytes, AppID: app.id})
	}, also)
}

// CreateBare makes such a link for a phone without any app: its owner has a home screen and what the system brings. So there is none where a
// phone is locked to its app.
func (s *Service) CreateBare(ctx context.Context, owner auth.Identity, platform string, also func(pgx.Tx, *Link) error) (*Link, error) {
	switch {
	case !s.on || !s.Shows(platform):
		return nil, ErrOff
	case !s.Whole(platform):
		return nil, ErrNeedsApp
	}
	return s.insertOwned(ctx, owner, &Link{Platform: platform}, func(pgx.Tx) error { return nil }, also)
}

func (s *Service) insertOwned(ctx context.Context, owner auth.Identity, l *Link, apps func(pgx.Tx) error, also func(pgx.Tx, *Link) error) (*Link, error) {
	l.ID = newID()
	_, nobodys := newKey() // the reference is forgotten here, so nobody can start it as a visitor
	expires, starts, _, _ := OwnLimits{}.stored()
	return l, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
INSERT INTO build_gateway_demo_links (id, reference_sha256, build_id, workspace_id, made_by, artifact, app, platform, expires_at, starts_left, made_with, owned)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, TRUE) RETURNING created_at`,
			l.ID, nobodys, l.BuildID, owner.WorkspaceID, owner.UserID, l.Artifact, l.App, l.Platform, expires, starts, owner.KeyName).Scan(&l.CreatedAt); err != nil {
			return err
		}
		if err := apps(tx); err != nil {
			return err
		}
		return also(tx, l)
	})
}

// KeepApp keeps the results of a build for as long as a link needs them, and no longer. It may be
// repeated. ErrAppGone: they are deleted already.
func (s *Service) KeepApp(ctx context.Context, buildID string) error {
	if err := s.keep(ctx, buildID); errors.Is(err, builds.ErrNoSuchFile) {
		return ErrAppGone
	} else if err != nil {
		return err
	}
	return nil
}

// Opening says how StartOwned opens a phone.
type Opening struct {
	// Person is who opens it: his orders and his open phones are counted for him, and a Mac of his own costs nothing. ""
	// is the maker of the phone.
	Person string
	// Phone is the phone that is opened: each has a day of its own, with its price.
	Phone string
	// Size is the one that it gets.
	Size Size
	// Key says what the viewer's key of a demo is, so that the owner gets the same one again in another browser.
	Key func(demo string) string
	// Also is done with the new demo. It returns where the machine finds the data of the phone; "" for one whose data is not kept.
	Also func(tx pgx.Tx, demo string) (dataURL string, err error)
	// Now: do not wait for the machine before, which may still save. Also has to see to it that this counts no more.
	Now bool
	// IdleSeconds is how long it may stand untouched, 0 for ever. It counts for a phone that is open already, too, unless KeepIdle: then
	// what was said for this opening goes on.
	IdleSeconds int
	KeepIdle    bool
}

// StartOwned opens the phone of an owned link. A phone that is open already stays as it is: then the answer is that demo,
// and fresh is false. ErrSaving: the machine of the opening before may still save the data.
func (s *Service) StartOwned(ctx context.Context, link string, o Opening) (d *Started, fresh bool, err error) {
	if !s.on {
		return nil, false, ErrOff
	}
	err = s.oneAtATime(ctx, func(tx pgx.Tx) error {
		// The demo is locked before the link, as everywhere (EndLink says why).
		var id string
		var viewer []byte
		err := tx.QueryRow(ctx, `
SELECT id, viewer_key_sha256 FROM build_gateway_demos WHERE link_id = $1 AND status <> 'ended' FOR UPDATE`, link).Scan(&id, &viewer)
		if err == nil {
			d = &Started{ID: id, ViewerKey: o.Key(id)}
			if !o.KeepIdle {
				if err := idleFor(ctx, tx, link, o.IdleSeconds); err != nil {
					return err
				}
			}
			if bytes.Equal(viewer, hashOf(d.ViewerKey)) {
				return nil
			}
			// The setting that the keys are made from is another one now.
			_, err = tx.Exec(ctx, `UPDATE build_gateway_demos SET viewer_key_sha256 = $2 WHERE id = $1`, id, hashOf(d.ViewerKey))
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var workspace, who, platform string
		var saves bool
		err = tx.QueryRow(ctx, `
SELECT workspace_id, `+person+`, platform, EXISTS (SELECT 1 FROM build_gateway_demos d WHERE d.link_id = l.id AND `+saving+`)
  FROM build_gateway_demo_links l WHERE id = $2 AND owned AND ended_at IS NULL FOR UPDATE`, s.limits.SaveWithin, link).
			Scan(&workspace, &who, &platform, &saves)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNoLink
		case err != nil:
			return err
		case s.kits[platform] == nil:
			return ErrOff
		case saves && !o.Now:
			return ErrSaving
		}
		who = cmp.Or(o.Person, who)
		// Such a phone keeps its place for as long as it is paid. So his phones leave one for others.
		var open int
		if err := tx.QueryRow(ctx, `
SELECT GREATEST(count(*) FILTER (WHERE d.workspace_id = $1), count(*) FILTER (WHERE d.person = $2))
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id WHERE d.status <> 'ended' AND l.owned`, workspace, who).Scan(&open); err != nil {
			return err
		}
		if open >= s.limits.OwnedPerSpace {
			return ErrWorkspace
		}
		if err := s.freeStarts(ctx, tx, workspace, who, true); err != nil {
			return err
		}
		if err := idleFor(ctx, tx, link, o.IdleSeconds); err != nil {
			return err
		}
		d, fresh = &Started{ID: newID()}, true
		d.ViewerKey = o.Key(d.ID)
		// Nobody waits for the machines before any more. This comes before Also, which locks the phone: WithMachine locks a demo
		// first too, and the other way round the two would stop each other.
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_demos SET saves = FALSE WHERE link_id = $1 AND saves`, link); err != nil {
			return err
		}
		data, err := o.Also(tx, d.ID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
INSERT INTO build_gateway_demos (id, link_id, workspace_id, person, viewer_key_sha256, data_url, phone_id, size, sized) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, TRUE)`,
			d.ID, link, workspace, who, hashOf(d.ViewerKey), data, o.Phone, cmp.Or(o.Size, Normal))
		return err
	})
	if err != nil {
		return nil, false, err
	}
	if fresh {
		s.log.Info("demo started", slog.String("demo_id", d.ID))
		s.soon()
	}
	st, err := s.state(ctx, d.ID)
	if err != nil {
		return nil, false, err
	}
	d.State = *st
	return d, fresh, nil
}

// idleFor sets how long the phone of a link may stand untouched. The pod that has its demo hears it with the next lease.
func idleFor(ctx context.Context, tx pgx.Tx, link string, seconds int) error {
	_, _, idle, _ := OwnLimits{IdleSeconds: seconds}.stored()
	_, err := tx.Exec(ctx, `UPDATE build_gateway_demo_links SET idle_seconds = $2 WHERE id = $1 AND idle_seconds IS DISTINCT FROM $2::int`, link, idle)
	return err
}

// PauseOwned ends the demo of an owned link, if there is one, and does also in the same step. No start
// goes on meanwhile. It works while demos are switched off, too.
func (s *Service) PauseOwned(ctx context.Context, link string, also func(pgx.Tx) error) error {
	return s.oneAtATime(ctx, func(tx pgx.Tx) error { return s.pause(ctx, tx, link, also) })
}

// TellOwned notes who gets a mail when the phone of an owned link begins, while no connected Mac can run it. Nobody else needs one:
// he is at its page.
func (s *Service) TellOwned(ctx context.Context, link, person string) error {
	done, err := s.pool.Exec(ctx, `UPDATE build_gateway_demos SET tell = $2 WHERE link_id = $1 AND `+stuck, link, person)
	if err == nil && done.RowsAffected() == 0 {
		return ErrNoDemo
	}
	return err
}

// Begins is a phone that begins after somebody has asked for a mail about it.
type Begins struct {
	Demo, Person string
	At           time.Time
}

// ToTell are those that have begun a moment ago. Later nobody can come any more, see expire.
func (s *Service) ToTell(ctx context.Context) ([]Begins, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, tell, begun_at FROM build_gateway_demos WHERE tell <> '' AND status <> 'ended' AND begun_at > now() - $1::interval ORDER BY begun_at`, comesWithin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Begins])
}

// EndOwned is PauseOwned for good: the link is over, nobody waits for a last save, and nothing keeps the app for it any more.
func (s *Service) EndOwned(ctx context.Context, link string, also func(pgx.Tx) error) error {
	var needed []string
	err := s.oneAtATime(ctx, func(tx pgx.Tx) error {
		// Before pause, which locks the phone: see StartOwned.
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_demos SET saves = FALSE WHERE link_id = $1 AND saves`, link); err != nil {
			return err
		}
		if err := s.pause(ctx, tx, link, also); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
UPDATE build_gateway_demo_links SET ended_at = COALESCE(ended_at, now()) WHERE id = $1 AND owned
RETURNING ARRAY(SELECT build_id FROM build_gateway_demo_link_apps WHERE link_id = $1 UNION SELECT build_id)`, link).Scan(&needed)
	})
	if err != nil {
		return err
	}
	for _, build := range needed {
		s.unneeded(ctx, build)
	}
	return nil
}

func (s *Service) pause(ctx context.Context, tx pgx.Tx, link string, also func(pgx.Tx) error) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM build_gateway_demos WHERE link_id = $1 AND status <> 'ended' FOR UPDATE`, link).Scan(&id)
	if err == nil {
		if err = s.away(ctx, tx, id); err == nil {
			err = end(ctx, tx, id, Paused)
		}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return also(tx)
}

// Machine is what package phones has to know of the machine of an opening, for the data of the phone.
type Machine struct {
	// Key is the SHA-256 of the key for the data in its order, nil before there is one.
	Key []byte
	// Ended: the visit is over.
	Ended bool
	// Saves: it has the data, so its order goes on after the end of the visit until it says that all is saved.
	Saves bool

	demo string
	link string
	apps []listedApp // of the phone of its owner, nil for one that is locked to its app
}

// WithMachine does f with the machine of a demo while nobody else changes the two, and keeps what f has made of Saves.
func (s *Service) WithMachine(ctx context.Context, demo string, f func(pgx.Tx, *Machine) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		m := Machine{demo: demo}
		err := tx.QueryRow(ctx, `
SELECT data_key_sha256, status = 'ended', saves, link_id, apps FROM build_gateway_demos WHERE id = $1 FOR UPDATE`, demo).Scan(&m.Key, &m.Ended, &m.Saves, &m.link, &m.apps)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoDemo
		}
		if err != nil {
			return err
		}
		if err := f(tx, &m); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE build_gateway_demos SET saves = $2 WHERE id = $1 AND saves <> $2`, demo, m.Saves)
		return err
	})
}

// SaveWithin is how long after the end the machine of a phone may take to save its data.
func (s *Service) SaveWithin() time.Duration { return s.limits.SaveWithin }

// Stand is a demo as the list of its owner shows it.
type Stand struct {
	State
	// PictureAt is when it showed its first picture.
	PictureAt *time.Time `json:"picture_at,omitempty"`
	EndedAt   *time.Time `json:"-"`
	// SavesUntil is there when it has ended and its machine may still save: until then at the latest.
	SavesUntil *time.Time `json:"-"`
	// Away: it has ended while its machine had no line, and nobody has heard of that since.
	Away bool `json:"-"`

	apps []listedApp // see Waits
}

// StandOf says where these demos stand, for whoever has made sure that he may know it. One that nobody
// knows any more is left out. It takes more than one look, so q has to be a transaction that sees one moment: a demo that ends
// between two of them would run and be over at once.
func (s *Service) StandOf(ctx context.Context, q Reader, ids []string) (map[string]Stand, error) {
	all := map[string]Stand{}
	if len(ids) == 0 {
		return all, nil
	}
	rows, err := q.Query(ctx, `
SELECT id, status, reason, picture_at, ended_at, CASE WHEN `+saving+` THEN ended_at + $1::interval END,
       status = 'ended' AND EXISTS (SELECT FROM build_gateway_demo_gaps g WHERE g.demo_id = d.id AND g.back_at IS NULL), apps
  FROM build_gateway_demos d WHERE id = ANY($2)`, s.limits.SaveWithin, ids)
	if err != nil {
		return nil, err
	}
	var id string
	var d Stand
	if _, err := pgx.ForEachRow(rows, []any{&id, &d.State.State, &d.Reason, &d.PictureAt, &d.EndedAt, &d.SavesUntil, &d.Away, &d.apps}, func() error {
		all[id] = d
		d.apps = nil // the next row reads into its own
		return nil
	}); err != nil {
		return nil, err
	}
	for id, d := range all {
		if d.State.State == Ended {
			continue // how it ended is all that is to be known
		}
		st, err := s.stateIn(ctx, q, id)
		if errors.Is(err, ErrNoDemo) {
			delete(all, id)
			continue
		}
		if err != nil {
			return nil, err
		}
		d.State = *st
		all[id] = d
	}
	return all, nil
}

// Whole says whether a phone of this platform has a home screen and more than one app for its owner, or is the one of a visitor.
func (s *Service) Whole(platform string) bool { return slices.Contains(s.whole, platform) }

// MostBytes is what an app may have.
func (s *Service) MostBytes() int64 { return s.limits.App }

// Shows says whether there are phones for the apps of this platform.
func (s *Service) Shows(platform string) bool { return s.kits[platform] != nil }

// Look says which app is in a file that somebody has sent from his own device, by the same rules as for a result of a
// build, or why no phone can show it. The archive itself was checked before.
func (s *Service) Look(ctx context.Context, platform string, f io.ReadSeeker, size int64) (string, error) {
	if !s.Shows(platform) {
		return "", ErrOff
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if platform == builds.PlatformAndroid {
		app, err := androidApp(f, size)
		return app.name, err
	}
	app, err := simulatorApp(f, size)
	if errors.Is(err, errNotAnApp) {
		return "", whyNoSimulatorApp(f, size)
	}
	return app.name, err
}

// whyNoSimulatorApp tells the app for real iPhones, which people take most often by mistake, from all other files.
func whyNoSimulatorApp(f io.ReadSeeker, size int64) error {
	z, err := zip.NewReader(&readerAt{r: f}, size)
	if err != nil {
		return ErrNoApp
	}
	for _, e := range z.File {
		if strings.HasPrefix(e.Name, "Payload/") {
			return ErrRealIPhone // the inside of an .ipa
		}
		if top, rest, _ := strings.Cut(e.Name, "/"); !strings.HasSuffix(top, ".app") || rest != "Info.plist" {
			continue
		}
		r, err := e.Open()
		if err != nil {
			return ErrNoApp
		}
		plist, err := io.ReadAll(io.LimitReader(r, 1<<20))
		_ = r.Close()
		if err == nil && bytes.Contains(plist, []byte("iPhoneOS")) {
			return ErrRealIPhone
		}
	}
	return ErrNoApp
}
