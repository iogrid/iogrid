// Package phones is the phone in the browser that stays (ADR 0008): it has an owner and a name, and it is
// there until its owner deletes it. The machine under it is not: each opening is a demo of package
// demos, with a fresh machine, and between two openings no Mac works for the phone.
//
// The state is in PostgreSQL, so any number of pods can do all of this. What concerns the phone and
// its opening together is one transaction (demos/owned.go), and all openings and ends go one after
// the other there: so a phone never has two openings.
package phones

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// Demos is what this package needs of demos.Service.
type Demos interface {
	CreateOwned(ctx context.Context, owner auth.Identity, buildID, artifact string, also func(pgx.Tx, *demos.Link) error) (*demos.Link, error)
	KeepApp(ctx context.Context, buildID string) error
	StartOwned(ctx context.Context, link string, key func(demo string) string, also func(tx pgx.Tx, demo string) error) (*demos.Started, bool, error)
	PauseOwned(ctx context.Context, link string, also func(pgx.Tx) error) error
	EndOwned(ctx context.Context, link string, also func(pgx.Tx) error) error
	StandOf(ctx context.Context, ids []string) (map[string]demos.Stand, error)
	Look(ctx context.Context, platform string, f io.ReadSeeker, size int64) (app string, err error)
	Shows(platform string) bool
	MostBytes() int64
}

// Builds is what it needs of builds.Service.
type Builds interface {
	Returned(ctx context.Context, workspaceID string) ([]*builds.Build, error)
	TakeApp(ctx context.Context, a builds.Sent) (*builds.Build, error)
	Room(ctx context.Context, workspaceID string, bytes int64) error
	Balance(ctx context.Context, workspaceID string) (builds.Balance, error)
}

// State is where a phone stands.
type State string

const (
	Paused  State = "paused"  // no Mac works for it
	Running State = "running" // it has an opening, which may still wait for a Mac
	Deleted State = "deleted" // it can be brought back until Phone.GoneAt
)

// Phone is a phone as its owner sees it.
type Phone struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	App      string `json:"app"`
	Platform string `json:"platform"`
	BuildID  string `json:"build_id"`
	// Stays: it is there until its owner deletes it. A temporary one is gone after its first opening.
	Stays     bool      `json:"stays"`
	State     State     `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	// Opening is there while the phone runs.
	Opening *Opening `json:"opening,omitempty"`
	// Last is how the opening before ended.
	Last *Last `json:"last,omitempty"`
	// GoneAt is there for a deleted one: from then on nobody can bring it back.
	GoneAt *time.Time `json:"gone_at,omitempty"`
}

// Opening is one stretch of time on one Mac.
type Opening struct {
	// Number is 1 for the first opening of the phone. Only the newest one will be allowed to save.
	Number int64 `json:"number"`
	demos.Stand
}

// Last is the end of an opening.
type Last struct {
	At     time.Time    `json:"at"`
	Reason demos.Reason `json:"reason"`
}

// App is a result of a build that a phone can be made with.
type App struct {
	BuildID  string `json:"build_id"`
	Artifact string `json:"artifact"`
	Platform string `json:"platform"`
	GitRef   string `json:"git_ref,omitempty"`
	// Sent: it came from a person's own device, and no build made it.
	Sent    bool      `json:"sent,omitempty"`
	BuiltAt time.Time `json:"built_at"`
}

// Refusals. Those of an opening and of an app are the ones of package demos.
var (
	ErrNoPhone = &demos.Refusal{Code: "not_found", Text: "there is no such phone"}
	ErrDeleted = &demos.Refusal{Code: "phone_deleted", Text: "the phone is deleted; bring it back first"}
	ErrName    = &demos.Refusal{Code: "wrong_name", Text: fmt.Sprintf("a name has 1 to %d characters", longestName)}
	ErrMany    = &demos.Refusal{Code: "too_many_phones", Text: "the workspace has too many phones; delete one first"}
	// ErrIPhone: whether other companies may use an iPhone in the browser is a question of Apple's licence (#865).
	ErrIPhone  = &demos.Refusal{Code: "iphone_not_open", Text: "iPhones in the browser are not open for this workspace yet; phones with Android are"}
	ErrAndroid = &demos.Refusal{Code: "android_not_open", Text: "phones with Android are switched off; iPhones are open for this workspace"}
)

const (
	longestName = 60
	// KeepDeleted is how long a deleted phone can be brought back.
	KeepDeleted = 7 * 24 * time.Hour
	// unopened is how long a temporary phone waits for its one opening.
	unopened = 7 * 24 * time.Hour
	// mostPhones of one workspace. It is no limit for a person, it only stops a program that has gone wild.
	mostPhones = 200
	sweepEvery = time.Minute
	sweepWait  = 30 * time.Second
)

// Options of New.
type Options struct {
	Pool   *pgxpool.Pool
	Demos  Demos
	Builds Builds
	// Secret is random text of which this package makes the viewers' keys.
	Secret string
	// IPhones are the workspaces that may have an iPhone. Everybody can have a phone with Android.
	IPhones []string
	Logger  *slog.Logger
}

// Service is the owner of the phones.
type Service struct {
	pool    *pgxpool.Pool
	demos   Demos
	builds  Builds
	key     []byte // of the viewers' keys
	permits []byte // of the permits to send an app
	iphones map[string]bool
	log     *slog.Logger
}

// New checks the options.
func New(o Options) (*Service, error) {
	if o.Pool == nil || o.Demos == nil || o.Builds == nil {
		return nil, errors.New("phones: a database, the demos and the builds are needed")
	}
	if len(o.Secret) < 32 {
		return nil, errors.New("phones: the secret needs at least 32 characters")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	key, err := hkdf.Key(sha256.New, []byte(o.Secret), nil, "iogrid phones: the key of a viewer", sha256.Size)
	if err != nil {
		return nil, err
	}
	permits, err := hkdf.Key(sha256.New, []byte(o.Secret), nil, "iogrid phones: a permit to send an app", sha256.Size)
	if err != nil {
		return nil, err
	}
	s := &Service{pool: o.Pool, demos: o.Demos, builds: o.Builds, key: key, permits: permits, iphones: map[string]bool{}, log: o.Logger}
	for _, w := range o.IPhones {
		s.iphones[w] = true
	}
	return s, nil
}

// EnsureSchema creates the table, under the lock that all tables of this service are made with.
func (s *Service) EnsureSchema(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_phones (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    name         TEXT NOT NULL,
    app          TEXT NOT NULL,
    platform     TEXT NOT NULL,
    build_id     TEXT NOT NULL,
    link_id      TEXT NOT NULL UNIQUE,  -- of package demos: the app, and who pays
    app_kept     BOOLEAN NOT NULL DEFAULT FALSE, -- the results of its build are kept for it
    stays        BOOLEAN NOT NULL,
    opening      BIGINT NOT NULL DEFAULT 0,      -- how often it was opened: the number of the newest opening
    demo_id      TEXT,                           -- the demo that is that opening
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    opened_at    TIMESTAMPTZ,
    deleted_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_phones_workspace ON build_gateway_phones (workspace_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_phones_due ON build_gateway_phones (id) WHERE deleted_at IS NOT NULL OR NOT stays OR NOT app_kept;
`)
	if err != nil {
		return fmt.Errorf("phones: ensure schema: %w", err)
	}
	return nil
}

// viewerKey is the key with which the page of the owner connects to a demo. It comes out of the id of the demo,
// so that he gets the same one again in another browser, and nothing but its hash is stored.
func (s *Service) viewerKey(demo string) string {
	m := hmac.New(sha256.New, s.key)
	_, _ = m.Write([]byte(demo))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// row is a phone as the table has it.
type row struct {
	Phone
	workspace, link string
	opening         int64
	demo            *string
	deletedAt       *time.Time
}

const columns = `id, workspace_id, name, app, platform, build_id, link_id, stays, opening, demo_id, created_at, deleted_at`

func scan(r pgx.CollectableRow) (p row, err error) {
	err = r.Scan(&p.ID, &p.workspace, &p.Name, &p.App, &p.Platform, &p.BuildID, &p.link, &p.Stays, &p.opening, &p.demo, &p.CreatedAt, &p.deletedAt)
	return p, err
}

// rows reads phones, and asks the demos where their openings stand. over says that a temporary one has had its opening.
func (s *Service) rows(ctx context.Context, where string, args ...any) (all []row, over map[string]bool, err error) {
	found, err := s.pool.Query(ctx, `SELECT `+columns+` FROM build_gateway_phones WHERE `+where, args...)
	if err != nil {
		return nil, nil, err
	}
	if all, err = pgx.CollectRows(found, scan); err != nil {
		return nil, nil, err
	}
	var ids []string
	for _, p := range all {
		if p.demo != nil {
			ids = append(ids, *p.demo)
		}
	}
	stands, err := s.demos.StandOf(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	over = map[string]bool{}
	for i := range all {
		p := &all[i]
		p.State = Paused
		if p.demo != nil {
			stand, known := stands[*p.demo] // an old one is forgotten after 90 days
			switch {
			case known && stand.State.State != demos.Ended:
				p.State, p.Opening = Running, &Opening{Number: p.opening, Stand: stand}
			case known && stand.EndedAt != nil:
				p.Last = &Last{At: *stand.EndedAt, Reason: stand.Reason}
			}
			over[p.ID] = !p.Stays && p.State != Running
		}
		if p.deletedAt != nil {
			gone := p.deletedAt.Add(KeepDeleted)
			p.State, p.Opening, p.GoneAt = Deleted, nil, &gone
		}
	}
	return all, over, nil
}

// find returns a phone of the workspace. Whoever asks for the phone of another one hears that there is none.
func (s *Service) find(ctx context.Context, workspaceID, id string) (*row, error) {
	all, over, err := s.rows(ctx, `id = $1 AND workspace_id = $2 AND (deleted_at IS NULL OR deleted_at > now() - $3::interval)`, id, workspaceID, KeepDeleted)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 || over[id] {
		return nil, ErrNoPhone
	}
	return &all[0], nil
}

// Get returns one phone of a workspace.
func (s *Service) Get(ctx context.Context, workspaceID, id string) (*Phone, error) {
	p, err := s.find(ctx, workspaceID, id)
	if err != nil {
		return nil, err
	}
	return &p.Phone, nil
}

// List returns the phones of a workspace, the newest first, and the deleted ones that can still be brought back
// behind all others.
func (s *Service) List(ctx context.Context, workspaceID string) ([]Phone, error) {
	all, over, err := s.rows(ctx, `workspace_id = $1 AND (deleted_at IS NULL OR deleted_at > now() - $2::interval)
 ORDER BY deleted_at IS NOT NULL, deleted_at DESC, created_at DESC, id`, workspaceID, KeepDeleted)
	if err != nil {
		return nil, err
	}
	phones := []Phone{}
	for _, p := range all {
		if !over[p.ID] {
			phones = append(phones, p.Phone)
		}
	}
	return phones, nil
}

// Platforms are those that this workspace may have a phone with.
func (s *Service) Platforms(workspaceID string) []string {
	platforms := []string{}
	if s.demos.Shows(builds.PlatformAndroid) {
		platforms = append(platforms, builds.PlatformAndroid)
	}
	if s.iphones[workspaceID] && s.demos.Shows(builds.PlatformIOS) {
		platforms = append(platforms, builds.PlatformIOS)
	}
	return platforms
}

// Apps are what a phone can be made with, the newest first: results of finished builds that look like an app, and
// apps from people's own devices. Only those for the Platforms of the workspace. Whether one of them is an app, Make finds
// out when it reads the file.
func (s *Service) Apps(ctx context.Context, workspaceID string) ([]App, error) {
	all, err := s.builds.Returned(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	apps, open := []App{}, s.Platforms(workspaceID)
	for _, b := range all {
		if !slices.Contains(open, b.Platform) {
			continue
		}
		ending := ".zip"
		if b.Platform == builds.PlatformAndroid {
			ending = ".apk"
		}
		for _, a := range b.Artifacts {
			if strings.HasSuffix(strings.ToLower(a.Name), ending) {
				apps = append(apps, App{BuildID: b.ID, Artifact: a.Name, Platform: b.Platform, GitRef: b.GitRef, Sent: b.Source == builds.SourceDevice, BuiltAt: a.UploadedAt})
			}
		}
	}
	return apps, nil
}

// New is what a new phone is made with.
type NewPhone struct {
	BuildID string `json:"build_id"`
	// Artifact names the result with the app. It may be empty if there is only one.
	Artifact string `json:"artifact"`
	// Name is what its owner calls it. Empty: as the app.
	Name string `json:"name"`
	// Temporary: it is gone after its first opening.
	Temporary bool `json:"temporary"`
	// User is who makes it. A Mac of his own costs him nothing.
	User string `json:"user"`
}

// Make makes a phone with the app of a finished build. It is not opened by that.
func (s *Service) Make(ctx context.Context, workspaceID string, n NewPhone) (*Phone, error) {
	name := ""
	if n.Name != "" {
		var err error
		if name, err = nameOf(n.Name); err != nil {
			return nil, err
		}
	}
	id := newID()
	// Its orders count for a key of the workspace's phones, by this name in billing-svc: whoever is signed in has none.
	owner := auth.Identity{WorkspaceID: workspaceID, UserID: n.User, KeyName: "phones:" + workspaceID}
	link, err := s.demos.CreateOwned(ctx, owner, n.BuildID, n.Artifact, func(tx pgx.Tx, l *demos.Link) error {
		if l.Platform == builds.PlatformIOS && !s.iphones[workspaceID] {
			return ErrIPhone
		}
		if name == "" {
			name = l.App
		}
		var have int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM build_gateway_phones WHERE workspace_id = $1`, workspaceID).Scan(&have); err != nil {
			return err
		}
		if have >= mostPhones {
			return ErrMany
		}
		_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			id, workspaceID, name, l.App, l.Platform, l.BuildID, l.ID, !n.Temporary)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := s.keepApp(context.WithoutCancel(ctx), id, link.BuildID); err != nil {
		s.log.WarnContext(ctx, "the app of a new phone is not kept, so it is taken back", "phone_id", id, "err", err)
		if undo := s.erase(context.WithoutCancel(ctx), id, link.ID, `TRUE`); undo != nil {
			s.log.WarnContext(ctx, "a phone without its app is still there", "phone_id", id, "err", undo)
		}
		return nil, err
	}
	s.log.InfoContext(ctx, "phone made", "phone_id", id, "build_id", link.BuildID, "workspace_id", workspaceID, "stays", !n.Temporary)
	return s.Get(ctx, workspaceID, id)
}

func (s *Service) keepApp(ctx context.Context, id, build string) error {
	ctx, cancel := context.WithTimeout(ctx, sweepWait)
	defer cancel()
	if err := s.demos.KeepApp(ctx, build); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE build_gateway_phones SET app_kept = TRUE WHERE id = $1`, id)
	return err
}

// Open begins an opening of the phone, or returns the one that goes on: fresh says which. It has the key for the page.
func (s *Service) Open(ctx context.Context, workspaceID, id string) (d *demos.Started, fresh bool, err error) {
	p, err := s.find(ctx, workspaceID, id)
	switch {
	case err != nil:
		return nil, false, err
	case p.State == Deleted:
		return nil, false, ErrDeleted
	case p.State == Paused && p.Platform == builds.PlatformIOS && !s.iphones[workspaceID]:
		return nil, false, ErrIPhone
	}
	d, fresh, err = s.demos.StartOwned(ctx, p.link, s.viewerKey, func(tx pgx.Tx, demo string) error {
		tag, err := tx.Exec(ctx, `
UPDATE build_gateway_phones SET opening = opening + 1, demo_id = $2, opened_at = now()
 WHERE id = $1 AND deleted_at IS NULL AND (stays OR opening = 0)`, id, demo)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrNoPhone // since it was read above it was deleted, or the one opening of a temporary one is over
		}
		return err
	})
	if fresh {
		s.log.InfoContext(ctx, "phone opened", "phone_id", id, "demo_id", d.ID)
	}
	return d, fresh, err
}

// Pause ends the opening of a phone. One that has none stays as it is.
func (s *Service) Pause(ctx context.Context, workspaceID, id string) error {
	p, err := s.find(ctx, workspaceID, id)
	if err != nil {
		return err
	}
	return s.demos.PauseOwned(ctx, p.link, func(pgx.Tx) error { return nil })
}

// Rename gives a phone another name.
func (s *Service) Rename(ctx context.Context, workspaceID, id, name string) (*Phone, error) {
	name, err := nameOf(name)
	if err != nil {
		return nil, err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE build_gateway_phones SET name = $3 WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`, id, workspaceID, name); err != nil {
		return nil, err
	}
	p, err := s.Get(ctx, workspaceID, id)
	if err == nil && p.State == Deleted {
		return nil, ErrDeleted
	}
	return p, err
}

// Delete ends the opening of a phone and lets nobody open it any more. It can be brought back for KeepDeleted, but not a
// temporary one. Deleting it again changes nothing.
func (s *Service) Delete(ctx context.Context, workspaceID, id string) error {
	p, err := s.find(ctx, workspaceID, id)
	if err != nil {
		return err
	}
	if !p.Stays {
		return s.erase(ctx, id, p.link, `NOT stays`)
	}
	return s.demos.PauseOwned(ctx, p.link, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE build_gateway_phones SET deleted_at = now() WHERE id = $1 AND deleted_at IS NULL`, id)
		return err
	})
}

// BringBack takes the deletion back.
func (s *Service) BringBack(ctx context.Context, workspaceID, id string) (*Phone, error) {
	if _, err := s.pool.Exec(ctx, `
UPDATE build_gateway_phones SET deleted_at = NULL WHERE id = $1 AND workspace_id = $2 AND deleted_at > now() - $3::interval`, id, workspaceID, KeepDeleted); err != nil {
		return nil, err
	}
	return s.Get(ctx, workspaceID, id)
}

var errStays = errors.New("phones: somebody has brought it back meanwhile")

// erase removes a phone for good, if due is still true for it then, and lets go of its app.
func (s *Service) erase(ctx context.Context, id, link, due string) error {
	err := s.demos.EndOwned(ctx, link, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM build_gateway_phones WHERE id = $1 AND (`+due+`)`, id)
		if err == nil && tag.RowsAffected() == 0 {
			err = errStays
		}
		return err
	})
	if errors.Is(err, errStays) {
		return nil
	}
	if err == nil {
		s.log.InfoContext(ctx, "phone removed", "phone_id", id)
	}
	return err
}

// longGone is what the table says of a phone whose days to be brought back are over.
var longGone = fmt.Sprintf(`deleted_at < now() - interval '%d seconds'`, int(KeepDeleted.Seconds()))

// Sweep removes what is over: deleted phones that nobody has brought back, and temporary ones that had their opening or
// were never opened. And it keeps the apps of phones where that has not worked yet. Every pod runs it, and all of it may
// be repeated.
func (s *Service) Sweep(ctx context.Context) error {
	never := fmt.Sprintf(`NOT stays AND opening = 0 AND created_at < now() - interval '%d seconds'`, int(unopened.Seconds()))
	all, over, err := s.rows(ctx, longGone+` OR `+never+` OR NOT stays AND opening > 0 OR NOT app_kept AND created_at < now() - interval '1 minute' ORDER BY id LIMIT 1000`)
	if err != nil {
		return err
	}
	var failed error
	for _, p := range all {
		switch {
		case over[p.ID]:
			err = s.erase(ctx, p.ID, p.link, `NOT stays`)
		case p.State == Running:
			err = nil
		default:
			if err = s.erase(ctx, p.ID, p.link, longGone+` OR `+never); err == nil {
				err = s.keepAgain(ctx, p)
			}
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// keepAgain keeps the app of a phone that is still there. When it is gone the phone goes too: it could never be opened.
func (s *Service) keepAgain(ctx context.Context, p row) error {
	var due bool
	err := s.pool.QueryRow(ctx, `SELECT NOT app_kept FROM build_gateway_phones WHERE id = $1`, p.ID).Scan(&due)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !due {
		return nil
	}
	if err == nil {
		err = s.keepApp(ctx, p.ID, p.BuildID)
	}
	if errors.Is(err, demos.ErrAppGone) {
		return s.erase(ctx, p.ID, p.link, `NOT app_kept`)
	}
	return err
}

// Run calls Sweep until ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	for {
		once, cancel := context.WithTimeout(ctx, sweepWait)
		if err := s.Sweep(once); err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "phones: not everything was removed, it is tried again", "err", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// nameOf takes a name as a person writes it, without what cannot be seen.
func nameOf(text string) (string, error) {
	if !utf8.ValidString(text) {
		return "", ErrName
	}
	text = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		// An invisible joiner holds many a sign together, such as a family or a flag.
		case r != '\u200d' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)):
			return -1
		}
		return r
	}, text)), " ")
	if n := utf8.RuneCountInString(text); n == 0 || n > longestName {
		return "", ErrName
	}
	return text, nil
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails
	return hex.EncodeToString(b[:])
}
