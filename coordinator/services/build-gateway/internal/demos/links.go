package demos

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// Link is a link as its maker sees it.
type Link struct {
	ID string `json:"id"`
	// URL is there once, in the answer that makes the link: only a hash of it is stored.
	URL string `json:"url,omitempty"`
	// Note is there once too: what its maker has to know before he gives the link away.
	Note     string `json:"note,omitempty"`
	BuildID  string `json:"build_id"`
	Artifact string `json:"artifact"`
	App      string `json:"app"`
	Platform string `json:"platform"`
	// Size is that of its phones, where there is a choice.
	Size      Size      `json:"size,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// The next four are there only if its maker has set such a limit, see OwnLimits.
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	StartsLeft  *int       `json:"starts_left,omitempty"`
	IdleSeconds *int       `json:"idle_seconds,omitempty"`
	MaxMinutes  *int       `json:"max_minutes,omitempty"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	// EndedWhy is there when its maker did not end it himself: app_does_not_start.
	EndedWhy string `json:"ended_why,omitempty"`
}

// OwnLimits is what the maker of a link may set for the phones that it starts, because he pays for
// them. Whatever he leaves out has no limit, and nobody sets one for him.
type OwnLimits struct {
	// IdleSeconds ends a phone that nobody has touched for so long.
	IdleSeconds int `json:"idle_seconds"`
	// MaxMinutes is how long one phone runs, and so what it costs at most.
	MaxMinutes int `json:"max_minutes"`
	// Starts is how many phones the link starts.
	Starts int `json:"starts"`
	// ExpiresAt is when the link starts no more phones. One that runs goes on.
	ExpiresAt *time.Time `json:"expires_at"`
}

const (
	minIdle     = 60 // the page warns half a minute before
	maxIdle     = 7 * 24 * 60 * 60
	maxStarts   = 1_000_000
	mostMinutes = 366 * 24 * 60
	// manyStarts and later is how the table says "no limit" to a link that has none, and later is
	// builds.KeepForGood for its last day. They are values and not NULL, because the pods of the
	// release before read the same table while a new one is rolled out, and cannot read a NULL
	// there. A start takes one away from manyStarts too, so half of it still says the same.
	manyStarts = 2_000_000_000
)

var errOwnLimits = &Refusal{"wrong_limit", fmt.Sprintf("idle_seconds must be from %d to %d, max_minutes from 1 to %d, starts from 1 to %d, and expires_at a time to come before the year 9999; leave out what shall have no limit",
	minIdle, maxIdle, mostMinutes, maxStarts)}

func (o OwnLimits) wrong(now time.Time) bool {
	return o.IdleSeconds != 0 && (o.IdleSeconds < minIdle || o.IdleSeconds > maxIdle) ||
		o.MaxMinutes < 0 || o.MaxMinutes > mostMinutes ||
		o.Starts < 0 || o.Starts > maxStarts ||
		o.ExpiresAt != nil && (!o.ExpiresAt.After(now) || o.ExpiresAt.Year() >= builds.KeepForGood.Year())
}

// stored is what the table says for them.
func (o OwnLimits) stored() (expires time.Time, starts int, idle, minutes *int) {
	expires, starts = builds.KeepForGood, cmp.Or(o.Starts, manyStarts)
	if o.ExpiresAt != nil {
		expires = *o.ExpiresAt
	}
	if o.IdleSeconds > 0 {
		idle = &o.IdleSeconds
	}
	if o.MaxMinutes > 0 {
		minutes = &o.MaxMinutes
	}
	return expires, starts, idle, minutes
}

// setLimits takes the two limits from the table, where each of them always has a value.
func (l *Link) setLimits(expires time.Time, starts int) {
	if expires.Before(builds.KeepForGood) {
		l.ExpiresAt = &expires
	}
	if starts < manyStarts/2 {
		l.StartsLeft = &starts
	}
}

const linkNote = "The phone says that it is at a made-up place. But every server that the app calls sees the address of the line at which the Mac stands, and so its region. So does a visitor whose browser is connected straight to the Mac."

// linkNoteAndroid says nothing about the place: that phone has none.
const linkNoteAndroid = "Every server that the app calls sees the address of the line at which the phone's machine stands, and so its region. So does a visitor whose browser is connected straight to that machine."

// CreateLink makes a link to the app that a build returned. artifact names the result;
// it may be empty if there is only one app among them that the phone can show. An empty size is the usual one.
func (s *Service) CreateLink(ctx context.Context, maker auth.Identity, buildID, artifact string, size Size, own OwnLimits) (*Link, error) {
	workspaceID := maker.WorkspaceID
	if !s.on {
		return nil, ErrOff
	}
	if own.wrong(time.Now()) {
		return nil, errOwnLimits
	}
	b, found, app, err := s.appOf(ctx, workspaceID, buildID, artifact, func(b *builds.Build) error { return s.mayLink(ctx, s.pool, b.ID) })
	if err != nil {
		return nil, err
	}
	if size, err = sizeIn(SizesOfLinks, b.Platform, size); err != nil {
		return nil, err
	}
	reference, hash := newKey()
	l := &Link{ID: newID(), URL: s.page + "#" + reference, Note: linkNote, BuildID: b.ID, Artifact: found.Name, App: app.name, Platform: b.Platform, Size: size}
	expires, starts, idle, minutes := own.stored()
	l.IdleSeconds, l.MaxMinutes = idle, minutes
	if b.Platform == builds.PlatformAndroid {
		l.Note = linkNoteAndroid
	}
	err = s.oneAtATime(ctx, func(tx pgx.Tx) error {
		if err := s.mayLink(ctx, tx, b.ID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
INSERT INTO build_gateway_demo_links (id, reference_sha256, build_id, workspace_id, made_by, artifact, app, platform, expires_at, starts_left, idle_seconds, made_with, max_minutes, size)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING created_at, expires_at`,
			l.ID, hash, b.ID, workspaceID, maker.UserID, l.Artifact, l.App, l.Platform, expires, starts, l.IdleSeconds, maker.KeyName, l.MaxMinutes, l.Size).Scan(&l.CreatedAt, &expires)
	})
	if err != nil {
		return nil, err
	}
	l.setLimits(expires, starts)
	// The results are deleted after 3 days, the link lives longer.
	if err := s.keep(ctx, b.ID); err != nil {
		_ = s.EndLink(ctx, workspaceID, b.ID, l.ID)
		if errors.Is(err, builds.ErrNoSuchFile) {
			return nil, ErrAppGone
		}
		return nil, err
	}
	s.log.Info("demo link made", slog.String("link_id", l.ID), slog.String("build_id", b.ID), slog.String("workspace_id", workspaceID))
	return l, nil
}

// theApp is what a file says about the app in it.
type theApp struct {
	name string // for the page
	// id is its package or its CFBundleIdentifier: a phone has one app of each. "": nobody can read it.
	id string
}

// appOf finds the app that a phone is to show: a result of a finished build. may is asked before the
// file is read.
func (s *Service) appOf(ctx context.Context, workspaceID, buildID, artifact string, may func(*builds.Build) error) (*builds.Build, *builds.Artifact, theApp, error) {
	b, err := s.builds.Get(ctx, workspaceID, buildID)
	if err != nil {
		return nil, nil, theApp{}, err
	}
	if s.kits[b.Platform] == nil {
		return nil, nil, theApp{}, ErrOff
	}
	if b.Status != builds.StatusSucceeded {
		return nil, nil, theApp{}, ErrBuildOpen
	}
	// Reading an archive takes seconds, and one is read at a time. So nobody waits for it twice
	// at the same moment, or for a link that he may not have: he would hold up the others.
	if _, waits := s.making.LoadOrStore(workspaceID, true); waits {
		return nil, nil, theApp{}, ErrOneLink
	}
	defer s.making.Delete(workspaceID)
	if err := may(b); err != nil {
		return nil, nil, theApp{}, err
	}
	found, app, err := s.findApp(ctx, b, artifact)
	return b, found, app, err
}

// mayLink refuses a link to a build that has enough of them. One that is used up is none any more once its last visitor is gone.
func (s *Service) mayLink(ctx context.Context, q Reader, buildID string) error {
	var live int
	if err := q.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_demo_links l WHERE build_id = $1 AND NOT owned AND ended_at IS NULL AND expires_at > now()
   AND (starts_left > 0 OR EXISTS (SELECT 1 FROM build_gateway_demos d WHERE d.link_id = l.id AND d.status <> 'ended'))`, buildID).Scan(&live); err != nil {
		return err
	}
	if live >= s.limits.LinksPerBuild {
		return ErrManyLinks
	}
	return nil
}

// keep keeps the results of the build as long as the last of its links lives. One that has ended
// because the app does not start counts for a week as well, so that its maker can look at the app.
//
// One call at a time, in all pods: else one that has seen no link any more could write that
// after another one has made a link, and the app would be deleted. And one at a time in this
// pod before that, because it needs a second connection to the database while it has the lock:
// many that wait for the lock would have them all. It also goes on when the caller has gone.
func (s *Service) keep(ctx context.Context, buildID string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	select {
	case s.keeping <- struct{}{}:
		defer func() { <-s.keeping }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-demos-keep', 0))`); err != nil {
			return err
		}
		var until *time.Time
		if err := tx.QueryRow(ctx, `
SELECT max(until) FROM (
  SELECT CASE WHEN ended_at IS NULL THEN expires_at ELSE LEAST(expires_at, ended_at + interval '7 days') END AS until
    FROM build_gateway_demo_links WHERE build_id = $1 AND (ended_at IS NULL OR ended_why <> '')
  UNION ALL
  SELECT l.expires_at FROM build_gateway_demo_link_apps a JOIN build_gateway_demo_links l ON l.id = a.link_id
   WHERE a.build_id = $1 AND l.ended_at IS NULL) links
 WHERE until > now()`, buildID).Scan(&until); err != nil {
			return err
		}
		return s.builds.Keep(ctx, buildID, until)
	})
}

// Links returns the links of a build, the newest first.
func (s *Service) Links(ctx context.Context, workspaceID, buildID string) ([]Link, error) {
	if _, err := s.builds.Get(ctx, workspaceID, buildID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
SELECT `+linkColumns+` FROM build_gateway_demo_links WHERE build_id = $1 AND workspace_id = $2 AND NOT owned ORDER BY created_at DESC LIMIT 100`, buildID, workspaceID)
	if err != nil {
		return nil, err
	}
	links, err := pgx.CollectRows(rows, scanLink)
	if links == nil {
		links = []Link{}
	}
	return links, err
}

const linkColumns = `id, build_id, artifact, app, platform, size, created_at, expires_at, starts_left, idle_seconds, max_minutes, ended_at, ended_why`

func scanLink(row pgx.CollectableRow) (l Link, err error) {
	var expires time.Time
	var starts int
	err = row.Scan(&l.ID, &l.BuildID, &l.Artifact, &l.App, &l.Platform, &l.Size, &l.CreatedAt, &expires, &starts, &l.IdleSeconds, &l.MaxMinutes, &l.EndedAt, &l.EndedWhy)
	l.setLimits(expires, starts)
	l.Size = l.Size.OfLink(l.Platform)
	return l, err
}

// SetLimits gives a link other limits, all four at once: what own leaves out has none from now
// on, as when a link is made. idle_seconds and max_minutes count for a phone of the link that runs
// within seconds. A link that is over stays over.
func (s *Service) SetLimits(ctx context.Context, workspaceID, buildID, id string, own OwnLimits) (*Link, error) {
	if own.wrong(time.Now()) {
		return nil, errOwnLimits
	}
	expires, starts, idle, minutes := own.stored()
	rows, err := s.pool.Query(ctx, `
UPDATE build_gateway_demo_links SET expires_at = $4, starts_left = $5, idle_seconds = $6, max_minutes = $7
 WHERE id = $1 AND workspace_id = $2 AND build_id = $3 AND NOT owned AND ended_at IS NULL AND expires_at > now()
RETURNING `+linkColumns, id, workspaceID, buildID, expires, starts, idle, minutes)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectExactlyOneRow(rows, scanLink)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoLink
	}
	if err != nil {
		return nil, err
	}
	// Its app is kept as long as the link lives, so now for longer or for less long. When this
	// fails the caller asks again, and the same call does the rest.
	if err := s.keep(ctx, buildID); errors.Is(err, builds.ErrNoSuchFile) {
		return nil, ErrAppGone
	} else if err != nil {
		return nil, err
	}
	s.log.Info("demo link has other limits", slog.String("link_id", l.ID), slog.String("build_id", l.BuildID), slog.String("workspace_id", workspaceID))
	return &l, nil
}

// Phone is a demo as the one who pays for it sees it.
type Phone struct {
	ID string `json:"id"`
	// LinkID is not there for the phone of an owner, which no link has started.
	LinkID   string `json:"link_id,omitempty"`
	BuildID  string `json:"build_id"`
	App      string `json:"app"`
	Platform string `json:"platform"`
	// State is waiting, starting or running.
	State     Status    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	// PictureAt is when it showed its first picture.
	PictureAt *time.Time `json:"picture_at,omitempty"`
}

// Phones returns the demos of the links of a workspace that have not ended, the newest first. The phones of "My phones" are not among them:
// this is what a key hears, and one of them may be a person's (ADR 0013).
func (s *Service) Phones(ctx context.Context, workspaceID string) ([]Phone, error) {
	rows, err := s.pool.Query(ctx, `
SELECT d.id, l.id, l.build_id, l.app, l.platform, d.status, d.created_at, d.picture_at
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
 WHERE d.workspace_id = $1 AND d.status <> 'ended' AND NOT l.owned ORDER BY d.created_at DESC LIMIT 100`, workspaceID)
	if err != nil {
		return nil, err
	}
	phones, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Phone])
	if phones == nil {
		phones = []Phone{}
	}
	return phones, err
}

// EndPhone ends one demo of a link of a workspace, and leaves its link alone. Ending it again changes
// nothing. It also works while demos are switched off, and for one whose visitor has gone.
func (s *Service) EndPhone(ctx context.Context, workspaceID, id string) error {
	var own bool
	if err := s.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
                WHERE d.id = $1 AND d.workspace_id = $2 AND NOT l.owned)`, id, workspaceID).Scan(&own); err != nil {
		return err
	}
	if !own {
		return ErrNoDemo
	}
	return s.end(ctx, id, EndedByMaker)
}

// EndLink ends a link and the demo that runs on it. Ending it again changes nothing.
func (s *Service) EndLink(ctx context.Context, workspaceID, buildID, id string) error {
	// Not while a start goes on, or its demo would not be seen here. And the demos are locked
	// before the link, as everywhere: the other way round waits for a demo that ends in the
	// same moment, which waits for the link.
	err := s.oneAtATime(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
SELECT d.id FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
 WHERE l.id = $1 AND l.workspace_id = $2 AND l.build_id = $3 AND NOT l.owned AND d.status <> 'ended' FOR UPDATE OF d`, id, workspaceID, buildID)
		if err != nil {
			return err
		}
		open, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
UPDATE build_gateway_demo_links SET ended_at = COALESCE(ended_at, now()), ended_why = '' WHERE id = $1 AND workspace_id = $2 AND build_id = $3 AND NOT owned`, id, workspaceID, buildID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoLink
		}
		for _, demo := range open {
			if err := s.away(ctx, tx, demo); err != nil {
				return err
			}
			if err := end(ctx, tx, demo, LinkEnded); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The link has ended, whatever happens to the files.
	if err := s.keep(ctx, buildID); err != nil && !errors.Is(err, builds.ErrNoSuchFile) {
		s.log.Warn("the results of a build are kept too long", slog.String("build_id", buildID), slog.String("error", err.Error()))
	}
	return nil
}

// EndWorkspace ends all links of a workspace and the demos that run on them, because its owner
// deletes the account. The rows go in the next hour, see tidy. Those of its phones are not here:
// phones.EraseWorkspace ends them.
func (s *Service) EndWorkspace(ctx context.Context, workspaceID string) error {
	rows, err := s.pool.Query(ctx, `
SELECT id, build_id FROM build_gateway_demo_links l WHERE workspace_id = $1 AND (ended_at IS NULL
    OR EXISTS (SELECT FROM build_gateway_demos d WHERE d.link_id = l.id AND d.status <> 'ended'))`, workspaceID)
	if err != nil {
		return err
	}
	type link struct{ ID, BuildID string }
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[link])
	if err != nil {
		return err
	}
	for _, l := range links {
		if err := s.EndLink(ctx, workspaceID, l.BuildID, l.ID); err != nil && !errors.Is(err, ErrNoLink) {
			return err
		}
	}
	return nil
}

// EndPerson ends the links that a person has made and pauses the phones that they have open, in
// whatever workspace, because they delete the account. A phone that stays belongs to its workspace:
// it is there for the others, with its data.
func (s *Service) EndPerson(ctx context.Context, person string) error {
	rows, err := s.pool.Query(ctx, `
SELECT id, build_id, workspace_id, FALSE FROM build_gateway_demo_links l WHERE made_by = $1 AND NOT owned AND (ended_at IS NULL
    OR EXISTS (SELECT FROM build_gateway_demos d WHERE d.link_id = l.id AND d.status <> 'ended'))
 UNION ALL
SELECT l.id, l.build_id, l.workspace_id, TRUE FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
 WHERE d.person = $1 AND l.owned AND d.status <> 'ended'`, person)
	if err != nil {
		return err
	}
	type link struct {
		ID, BuildID, Workspace string
		Owned                  bool
	}
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[link])
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.Owned {
			err = s.PauseOwned(ctx, l.ID, func(pgx.Tx) error { return nil })
		} else {
			err = s.EndLink(ctx, l.Workspace, l.BuildID, l.ID)
		}
		if err != nil && !errors.Is(err, ErrNoLink) {
			return err
		}
	}
	return nil
}

// findApp returns the result that is an app for the phone of a demo, and the name of the app.
func (s *Service) findApp(ctx context.Context, b *builds.Build, artifact string) (*builds.Artifact, theApp, error) {
	no := func(why error) (*builds.Artifact, theApp, error) { return nil, theApp{}, why }
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	case <-ctx.Done():
		return no(ctx.Err())
	}
	ending, kind, read, none := ".zip", "an app for the simulator", simulatorApp, ErrNoApp
	if b.Platform == builds.PlatformAndroid {
		ending, kind, read, none = ".apk", "an APK for this phone", androidApp, errNoAPK
	}
	var found *builds.Artifact
	var app theApp
	for i := range b.Artifacts {
		a := &b.Artifacts[i]
		if artifact != "" && a.Name != artifact || !strings.HasSuffix(strings.ToLower(a.Name), ending) {
			continue
		}
		_, f, err := s.builds.OpenResult(ctx, b.WorkspaceID, b.ID, a.Name)
		if err != nil {
			return no(err)
		}
		one, err := read(f, a.SizeBytes)
		_ = f.Close()
		var refused *Refusal
		switch {
		case errors.As(err, &refused):
			none = refused
			continue
		case errors.Is(err, errNotAnApp):
			continue
		case err != nil:
			return no(err)
		case found != nil:
			return no(&Refusal{ErrNoApp.Code, fmt.Sprintf(`more than one result is %s: name one with "artifact", for example %q`, kind, found.Name)})
		}
		found, app = a, one
	}
	switch {
	case found == nil && len(b.Artifacts) == 0:
		return no(ErrAppGone)
	case found == nil:
		return no(none)
	case found.SizeBytes > s.limits.App:
		return no(&Refusal{ErrTooLarge.Code, fmt.Sprintf("%s: it may have %d MB", ErrTooLarge.Text, s.limits.App>>20)})
	}
	return found, app, nil
}

var errNotAnApp = errors.New("not an app for the simulator")

// simulatorApp returns the name of the app in the zip: one folder Name.app at its top,
// made for the simulator. The archive itself was checked when the Mac returned it.
func simulatorApp(f io.ReadSeeker, size int64) (theApp, error) {
	z, err := zip.NewReader(&readerAt{r: f}, size)
	if errors.Is(err, zip.ErrFormat) {
		return theApp{}, errNotAnApp
	}
	if err != nil {
		return theApp{}, err
	}
	var app string
	var info *zip.File
	for _, e := range z.File {
		top, rest, _ := strings.Cut(e.Name, "/")
		if name, ok := strings.CutSuffix(top, ".app"); ok && name != "" {
			if app != "" && app != name {
				return theApp{}, errNotAnApp
			}
			app = name
			if rest == "Info.plist" {
				info = e
			}
		}
	}
	if info == nil {
		return theApp{}, errNotAnApp
	}
	r, err := info.Open()
	if err != nil {
		return theApp{}, err
	}
	defer func() { _ = r.Close() }()
	plist, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return theApp{}, err
	}
	// CFBundleSupportedPlatforms. The word stands there as it is in both forms of a plist.
	if !bytes.Contains(plist, []byte("iPhoneSimulator")) {
		return theApp{}, errNotAnApp
	}
	return theApp{name: shown(app), id: archive.BundleID(plist)}, nil
}

// The phone with Android of a demo (docs/adr/0007).
const (
	phoneProcessor = "arm64-v8a"
	phoneSDK       = 34
	phonePlain     = 30 // from this targetSdk on it wants the table of the resources as it is, not packed
)

// androidApp returns the name of the app in the APK, or a Refusal if the phone cannot show it.
func androidApp(f io.ReadSeeker, size int64) (theApp, error) {
	a, err := apk.Read(f, size)
	var bad *archive.Problem
	switch {
	case errors.As(err, &bad):
		return theApp{}, &Refusal{ErrNoApp.Code, "no result of this build is an APK that a phone takes: " + bad.Error()}
	case err != nil:
		return theApp{}, err
	case a.Part:
		return theApp{}, &Refusal{ErrNoApp.Code, "the APK is only a part of an app: build one that has all of it"}
	case !a.RunsOn(phoneProcessor):
		return theApp{}, ErrWrongProcessor
	case a.MinSDK > phoneSDK:
		return theApp{}, ErrNeedsNewer
	case a.NoCode:
		return theApp{}, errNoCode
	case !a.ResourcesPlain && a.TargetSDK >= phonePlain && a.Unsigned() == "": // else the phone packs it anew
		return theApp{}, errPacked
	case !a.Opens:
		return theApp{}, errNoIcon
	}
	return theApp{name: shown(a.Name), id: a.Package}, nil
}

// shown makes a name of the maker fit for the page of a stranger.
func shown(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 || r == 0xfffd || r >= 0x200b && r <= 0x200f || r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 60 {
		name = string(r[:59]) + "…"
	}
	return name
}

// readerAt makes a file of the store fit for archive/zip.
type readerAt struct {
	mu sync.Mutex
	r  io.ReadSeeker
}

func (r *readerAt) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.r.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(r.r, p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	return n, err
}
