package demos

import (
	"archive/zip"
	"bytes"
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
	Note       string     `json:"note,omitempty"`
	BuildID    string     `json:"build_id"`
	Artifact   string     `json:"artifact"`
	App        string     `json:"app"`
	Platform   string     `json:"platform"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	StartsLeft int        `json:"starts_left"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	// EndedWhy is there when its maker did not end it himself: app_does_not_start.
	EndedWhy string `json:"ended_why,omitempty"`
}

const linkNote = "The phone says that it is at a made-up place. But every server that the app calls sees the address of the line at which the Mac stands, and so its region. So does a visitor whose browser is connected straight to the Mac."

// linkNoteAndroid says nothing about the place: that phone has none.
const linkNoteAndroid = "Every server that the app calls sees the address of the line at which the phone's machine stands, and so its region. So does a visitor whose browser is connected straight to that machine."

// CreateLink makes a link to the app that a build returned. artifact names the result;
// it may be empty if there is only one app among them that the phone can show.
func (s *Service) CreateLink(ctx context.Context, maker auth.Identity, buildID, artifact string) (*Link, error) {
	workspaceID := maker.WorkspaceID
	if !s.on {
		return nil, ErrOff
	}
	b, err := s.builds.Get(ctx, workspaceID, buildID)
	if err != nil {
		return nil, err
	}
	if s.kits[b.Platform] == nil {
		return nil, ErrOff
	}
	if b.Status != builds.StatusSucceeded {
		return nil, ErrBuildOpen
	}
	// Reading an archive takes seconds, and one is read at a time. So nobody waits for it twice
	// at the same moment, or for a link that he may not have: he would hold up the others.
	if _, waits := s.making.LoadOrStore(workspaceID, true); waits {
		return nil, ErrOneLink
	}
	defer s.making.Delete(workspaceID)
	if err := s.mayLink(ctx, s.pool, b.ID); err != nil {
		return nil, err
	}
	found, app, err := s.findApp(ctx, b, artifact)
	if err != nil {
		return nil, err
	}
	reference, hash := newKey()
	l := &Link{ID: newID(), URL: s.page + "#" + reference, Note: linkNote, BuildID: b.ID, Artifact: found.Name, App: app, Platform: b.Platform, StartsLeft: s.limits.LinkStarts}
	if b.Platform == builds.PlatformAndroid {
		l.Note = linkNoteAndroid
	}
	err = s.oneAtATime(ctx, func(tx pgx.Tx) error {
		if err := s.mayLink(ctx, tx, b.ID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
INSERT INTO build_gateway_demo_links (id, reference_sha256, build_id, workspace_id, made_by, artifact, app, platform, expires_at, starts_left, made_with)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now() + $9::interval, $10, $11) RETURNING created_at, expires_at`,
			l.ID, hash, b.ID, workspaceID, maker.UserID, l.Artifact, l.App, l.Platform, s.limits.LinkLife, l.StartsLeft, maker.KeyName).Scan(&l.CreatedAt, &l.ExpiresAt)
	})
	if err != nil {
		return nil, err
	}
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

// mayLink refuses a link to a build that has enough of them.
func (s *Service) mayLink(ctx context.Context, q querier, buildID string) error {
	var live int
	if err := q.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_demo_links WHERE build_id = $1 AND ended_at IS NULL AND expires_at > now()`, buildID).Scan(&live); err != nil {
		return err
	}
	if live >= s.limits.LinksPerBuild {
		return ErrManyLinks
	}
	return nil
}

// keep keeps the results of the build as long as the last of its links lives. One that has ended
// because the app does not start counts as well, so that its maker can look at the app.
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
SELECT max(expires_at) FROM build_gateway_demo_links
 WHERE build_id = $1 AND (ended_at IS NULL OR ended_why <> '') AND expires_at > now()`, buildID).Scan(&until); err != nil {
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
SELECT id, build_id, artifact, app, platform, created_at, expires_at, starts_left, ended_at, ended_why
  FROM build_gateway_demo_links WHERE build_id = $1 AND workspace_id = $2 ORDER BY created_at DESC LIMIT 100`, buildID, workspaceID)
	if err != nil {
		return nil, err
	}
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (l Link, err error) {
		err = row.Scan(&l.ID, &l.BuildID, &l.Artifact, &l.App, &l.Platform, &l.CreatedAt, &l.ExpiresAt, &l.StartsLeft, &l.EndedAt, &l.EndedWhy)
		return l, err
	})
	if links == nil {
		links = []Link{}
	}
	return links, err
}

// EndLink ends a link and the demo that runs on it. Ending it again changes nothing.
func (s *Service) EndLink(ctx context.Context, workspaceID, buildID, id string) error {
	// Not while a start goes on, or its demo would not be seen here. And the demos are locked
	// before the link, as everywhere: the other way round waits for a demo that ends in the
	// same moment, which waits for the link.
	err := s.oneAtATime(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
SELECT d.id FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
 WHERE l.id = $1 AND l.workspace_id = $2 AND l.build_id = $3 AND d.status <> 'ended' FOR UPDATE OF d`, id, workspaceID, buildID)
		if err != nil {
			return err
		}
		open, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
UPDATE build_gateway_demo_links SET ended_at = COALESCE(ended_at, now()), ended_why = '' WHERE id = $1 AND workspace_id = $2 AND build_id = $3`, id, workspaceID, buildID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoLink
		}
		for _, demo := range open {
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

// findApp returns the result that is an app for the phone of a demo, and the name of the app.
func (s *Service) findApp(ctx context.Context, b *builds.Build, artifact string) (*builds.Artifact, string, error) {
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	ending, kind, read, none := ".zip", "an app for the simulator", simulatorApp, ErrNoApp
	if b.Platform == builds.PlatformAndroid {
		ending, kind, read, none = ".apk", "an APK for this phone", androidApp, errNoAPK
	}
	var found *builds.Artifact
	var app string
	for i := range b.Artifacts {
		a := &b.Artifacts[i]
		if artifact != "" && a.Name != artifact || !strings.HasSuffix(strings.ToLower(a.Name), ending) {
			continue
		}
		_, f, err := s.builds.OpenResult(ctx, b.WorkspaceID, b.ID, a.Name)
		if err != nil {
			return nil, "", err
		}
		name, err := read(f, a.SizeBytes)
		_ = f.Close()
		var no *Refusal
		switch {
		case errors.As(err, &no):
			none = no
			continue
		case errors.Is(err, errNotAnApp):
			continue
		case err != nil:
			return nil, "", err
		case found != nil:
			return nil, "", &Refusal{ErrNoApp.Code, fmt.Sprintf(`more than one result is %s: name one with "artifact", for example %q`, kind, found.Name)}
		}
		found, app = a, name
	}
	switch {
	case found == nil && len(b.Artifacts) == 0:
		return nil, "", ErrAppGone
	case found == nil:
		return nil, "", none
	case found.SizeBytes > s.limits.App:
		return nil, "", &Refusal{ErrTooLarge.Code, fmt.Sprintf("%s: it may have %d MB", ErrTooLarge.Text, s.limits.App>>20)}
	}
	return found, app, nil
}

var errNotAnApp = errors.New("not an app for the simulator")

// simulatorApp returns the name of the app in the zip: one folder Name.app at its top,
// made for the simulator. The archive itself was checked when the Mac returned it.
func simulatorApp(f io.ReadSeeker, size int64) (string, error) {
	z, err := zip.NewReader(&readerAt{r: f}, size)
	if errors.Is(err, zip.ErrFormat) {
		return "", errNotAnApp
	}
	if err != nil {
		return "", err
	}
	var app string
	var info *zip.File
	for _, e := range z.File {
		top, rest, _ := strings.Cut(e.Name, "/")
		if name, ok := strings.CutSuffix(top, ".app"); ok && name != "" {
			if app != "" && app != name {
				return "", errNotAnApp
			}
			app = name
			if rest == "Info.plist" {
				info = e
			}
		}
	}
	if info == nil {
		return "", errNotAnApp
	}
	r, err := info.Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	plist, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return "", err
	}
	// CFBundleSupportedPlatforms. The word stands there as it is in both forms of a plist.
	if !bytes.Contains(plist, []byte("iPhoneSimulator")) {
		return "", errNotAnApp
	}
	return shown(app), nil
}

// The phone with Android of a demo (docs/adr/0007).
const (
	phoneProcessor = "arm64-v8a"
	phoneSDK       = 34
)

// androidApp returns the name of the app in the APK, or a Refusal if the phone cannot show it.
func androidApp(f io.ReadSeeker, size int64) (string, error) {
	a, err := apk.Read(f, size)
	var bad *archive.Problem
	switch {
	case errors.As(err, &bad):
		return "", &Refusal{ErrNoApp.Code, "no result of this build is an APK that a phone takes: " + bad.Error()}
	case err != nil:
		return "", err
	case a.Part:
		return "", &Refusal{ErrNoApp.Code, "the APK is only a part of an app: build one that has all of it"}
	case !a.RunsOn(phoneProcessor):
		return "", ErrWrongProcessor
	case a.MinSDK > phoneSDK:
		return "", ErrNeedsNewer
	}
	return shown(a.Name), nil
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
