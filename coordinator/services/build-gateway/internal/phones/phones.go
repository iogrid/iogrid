// Package phones is the phone in the browser that stays (ADR 0008): it has an owner and a name, and it is
// there until its owner deletes it. The machine under it is not: each opening is a demo of package
// demos, with a fresh machine, and between two openings no Mac works for the phone. Its data lies in the store
// meanwhile, see data.go.
//
// The state is in PostgreSQL, so any number of pods can do all of this. What concerns the phone and
// its opening together is one transaction (demos/owned.go), and all openings and ends go one after
// the other there: so a phone never has two openings.
package phones

import (
	"cmp"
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
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

// Demos is what this package needs of demos.Service.
type Demos interface {
	CreateOwned(ctx context.Context, owner auth.Identity, buildID, artifact string, also func(pgx.Tx, *demos.Link) error) (*demos.Link, error)
	CreateBare(ctx context.Context, owner auth.Identity, platform string, also func(pgx.Tx, *demos.Link) error) (*demos.Link, error)
	KeepApp(ctx context.Context, buildID string) error
	KeepApps(ctx context.Context, link string) (seen []string, err error)
	AppsOf(ctx context.Context, q demos.Reader, links []string) (map[string][]demos.OwnedApp, error)
	AddApp(ctx context.Context, workspaceID, link, buildID, artifact string, also demos.Also) error
	RemoveApp(ctx context.Context, link, id string, also demos.Also) error
	AppsCame(ctx context.Context, tx pgx.Tx, m *demos.Machine, refused map[string]string, also demos.Also) error
	AppsDone(ctx context.Context, tx pgx.Tx, m *demos.Machine, said map[string]string, also demos.Also) (let []string, err error)
	Whole(platform string) bool
	StartOwned(ctx context.Context, link string, o demos.Opening) (*demos.Started, bool, error)
	PauseOwned(ctx context.Context, link string, also func(pgx.Tx) error) error
	EndOwned(ctx context.Context, link string, also func(pgx.Tx) error) error
	TellOwned(ctx context.Context, link, person string) error
	ToTell(ctx context.Context) ([]demos.Begins, error)
	StandOf(ctx context.Context, q demos.Reader, ids []string) (map[string]demos.Stand, error)
	WithMachine(ctx context.Context, demo string, f func(pgx.Tx, *demos.Machine) error) error
	SaveWithin() time.Duration
	Look(ctx context.Context, platform string, f io.ReadSeeker, size int64) (app string, err error)
	Shows(platform string) bool
	MostBytes() int64
	CreateLink(ctx context.Context, maker auth.Identity, buildID, artifact string, size demos.Size, own demos.OwnLimits) (*demos.Link, error)
	ShownBy(ctx context.Context, workspaceID string) ([]demos.Shown, error)
	CountsFor() time.Duration
	EndShown(ctx context.Context, workspaceID, id string) error
	EndVisit(ctx context.Context, workspaceID, link, visit string) error
}

// Builds is what it needs of builds.Service.
type Builds interface {
	Get(ctx context.Context, workspaceID, id string) (*builds.Build, error)
	Spent(ctx context.Context, workspaceID string, ids []string) (map[string]builds.Spent, error)
	Returned(ctx context.Context, workspaceID string) ([]*builds.Build, error)
	TakeApp(ctx context.Context, a builds.Sent) (*builds.Build, error)
	Room(ctx context.Context, workspaceID string, bytes int64) error
	Balance(ctx context.Context, workspaceID string) (builds.Balance, error)
	MinutesSince(ctx context.Context, workspaceID string, begins map[string]time.Time, b builds.Balance) (map[string]int, error)
}

// State is where a phone stands.
type State string

const (
	Paused  State = "paused"  // no Mac works for it
	Running State = "running" // it has an opening, which may still wait for a Mac
	Saving  State = "saving"  // its opening is over, and the Mac still saves its data
	Deleted State = "deleted" // it can be brought back until Phone.GoneAt
)

// Phone is a phone as its owner sees it.
type Phone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// App and BuildID are those of its oldest app, and Apps are all of them, the oldest first. A phone may have none.
	App      string `json:"app"`
	Platform string `json:"platform"`
	// Size is the one that it opens with the next time. Opening says the one that it has now.
	Size    demos.Size       `json:"size,omitempty"`
	BuildID string           `json:"build_id"`
	Apps    []demos.OwnedApp `json:"apps"`
	// Stays: it is there until its owner deletes it. A temporary one is gone after its first opening.
	Stays     bool      `json:"stays"`
	State     State     `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	// Opening is there while the phone runs.
	Opening *Opening `json:"opening,omitempty"`
	// Last is how the opening before ended.
	Last *Last `json:"last,omitempty"`
	// Whole: it has a home screen, and takes more apps. A temporary one takes none.
	Whole bool `json:"whole"`
	// WithKey: a program has made it with a key of the workspace, and no person. Only such a phone opens with a key (OfKeys).
	WithKey bool `json:"made_with_key,omitempty"`
	// Keeps: its data is kept, too, and not only the phone.
	Keeps bool `json:"keeps_data"`
	// Data is what is kept now, and Before the version before it. Neither is there before there is something.
	Data   *Kept `json:"data,omitempty"`
	Before *Kept `json:"before,omitempty"`
	// Trouble says that the end of the last opening is in no save, or why the phone did not start with its data: too_large,
	// not_sent, not_packed, unreadable, other_system, or cut_off when the Mac has vanished without a word.
	Trouble string `json:"trouble,omitempty"`
	// SavesUntil is there while it is Saving: until then at the latest.
	SavesUntil *time.Time `json:"saves_until,omitempty"`
	// GoneAt is there for a deleted one: from then on nobody can bring it back.
	GoneAt *time.Time `json:"gone_at,omitempty"`
	// UnpaidSince: since then the credit is not enough for keeping its data. Nothing is deleted because of it.
	UnpaidSince *time.Time `json:"storage_unpaid_since,omitempty"`
	// Cost is there in the list of all phones, when billing-svc answers.
	Cost *Cost `json:"cost,omitempty"`
}

// Kept is one version of a phone's data.
type Kept struct {
	Version int64     `json:"version"`
	SavedAt time.Time `json:"saved_at"`
	Bytes   int64     `json:"bytes"`
}

// Opening is one stretch of time on one Mac.
type Opening struct {
	// Number is 1 for the first opening of the phone. Only the newest one may save.
	Number int64 `json:"number"`
	demos.Stand
}

// Last is the end of an opening.
type Last struct {
	At     time.Time    `json:"at"`
	Reason demos.Reason `json:"reason"`
	// Away: the Mac had no line then. So nobody knows whether it still saves.
	Away bool `json:"away,omitempty"`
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
	// ErrTemporary: one more app is there at the next opening, and this phone has none.
	ErrTemporary = &demos.Refusal{Code: "phone_temporary", Text: "a temporary phone is gone after its first opening, so it takes no other app; make one that stays"}
	// ErrResizeKept: the size of a phone that stays may not change until the Mac trial iphone-sizes-1 proves a kept phone's
	// apps, files, settings and icons survive the reshape (Refs #1062 rollout). A new phone may be any size.
	ErrResizeKept = &demos.Refusal{Code: "resize_kept", Text: "the size of a kept phone cannot change yet"}
	ErrName       = &demos.Refusal{Code: "wrong_name", Text: fmt.Sprintf("a name has 1 to %d characters", longestName)}
	ErrMany       = &demos.Refusal{Code: "too_many_phones", Text: "the workspace has too many phones; delete one first"}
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
	// Data is for keeping their data. nil: only the phones are kept.
	Data *Data
	// Ledger charges for that data. nil: it costs nothing.
	Ledger Ledger
	// ResizeKept lets the size of a phone that stays change. It is off until the Mac trial iphone-sizes-1 proves a kept
	// phone's apps, files, settings and icons survive the phone↔tablet reshape (Refs #1062 rollout); until then Change
	// refuses it. A new phone, and a temporary one, are not touched by this.
	ResizeKept bool
	Logger     *slog.Logger
}

// Service is the owner of the phones.
type Service struct {
	pool    *pgxpool.Pool
	demos   Demos
	builds  Builds
	ledger  Ledger // see storage.go. nil when nothing is charged for data
	key     []byte // of the viewers' keys
	permits []byte // of the permits to send an app
	iphones map[string]bool
	log     *slog.Logger

	// See data.go. files is nil when no data is kept.
	files   s3artifact.Storage
	wrap    *wrapping
	dataURL string
	kept    map[string]bool // platforms
	most    int64           // bytes of all phones in the store
	share   int64           // of one workspace
	each    int64           // bytes of one package
	places  *builds.Places

	resizeKept bool // see Options.ResizeKept: off until the Mac trial, so Change refuses a kept phone's resize
	ofKeys     bool // see OfKeys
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
	s := &Service{pool: o.Pool, demos: o.Demos, builds: o.Builds, ledger: o.Ledger, key: key, permits: permits, iphones: map[string]bool{}, resizeKept: o.ResizeKept, log: o.Logger}
	for _, w := range o.IPhones {
		s.iphones[w] = true
	}
	if o.Data == nil {
		return s, nil
	}
	if o.Data.Storage == nil || o.Data.URL == "" {
		return nil, errors.New("phones: their data needs an object store, and an address of this service for the machines")
	}
	if s.wrap, err = newWrapping(o.Data.Secret); err != nil {
		return nil, err
	}
	s.files, s.dataURL, s.kept = o.Data.Storage, strings.TrimRight(o.Data.URL, "/"), map[string]bool{}
	for _, p := range o.Data.Platforms {
		s.kept[p] = true
	}
	s.most, s.share, s.each = o.Data.shares()
	s.places = builds.NewPlaces(parallelSaves, savesPerSpace)
	return s, nil
}

// OfKeys is this service for a program that shows a key of the workspace: for each of its calls there are only the phones that were made
// with a key. The phone of a person has the sign-ins of that person in it, and keys lie in many a build system.
func (s *Service) OfKeys() *Service {
	of := *s
	of.ofKeys = true
	return &of
}

// EnsureSchema creates the tables, under the lock that all tables of this service are made with.
func (s *Service) EnsureSchema(ctx context.Context) error {
	// By itself, as demos.EnsureSchema says.
	_, err := s.pool.Exec(ctx, `ALTER TABLE IF EXISTS build_gateway_phones ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS version_before BIGINT NOT NULL DEFAULT 0, ADD COLUMN IF NOT EXISTS versions BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS data_key BYTEA, ADD COLUMN IF NOT EXISTS stored_on DATE, ADD COLUMN IF NOT EXISTS stored_asked_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS unpaid_since TIMESTAMPTZ, ADD COLUMN IF NOT EXISTS with_key BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS size TEXT NOT NULL DEFAULT 'small', ADD COLUMN IF NOT EXISTS sized BOOLEAN NOT NULL DEFAULT FALSE`)
	if err != nil {
		return fmt.Errorf("phones: ensure schema: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_phones (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    name         TEXT NOT NULL,
    app          TEXT NOT NULL,
    platform     TEXT NOT NULL,
    build_id     TEXT NOT NULL,
    link_id      TEXT NOT NULL UNIQUE,  -- of package demos: the app, and who pays
    app_kept     BOOLEAN NOT NULL DEFAULT FALSE, -- the files of its apps are kept for it, as far as they are still there
    stays        BOOLEAN NOT NULL,
    opening      BIGINT NOT NULL DEFAULT 0,      -- how often it was opened: the number of the newest opening
    demo_id      TEXT,                           -- the demo that is that opening
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    opened_at    TIMESTAMPTZ,
    deleted_at   TIMESTAMPTZ,
    version        BIGINT NOT NULL DEFAULT 0, -- of its data, which the next opening begins with. 0: nothing was ever saved
    version_before BIGINT NOT NULL DEFAULT 0, -- kept for the case that it cannot be read
    versions       BIGINT NOT NULL DEFAULT 0, -- the last number that was given
    data_key       BYTEA,                     -- wrapped, see seal.go. Without it nobody can read what the store has
    stored_on       DATE,        -- the last day, by UTC, that is paid for its data, see storage.go
    stored_asked_at TIMESTAMPTZ, -- when a pod asked for the next one
    unpaid_since    TIMESTAMPTZ, -- the credit was not enough for a day, and since then for none
    with_key        BOOLEAN NOT NULL DEFAULT FALSE, -- made with a key of the workspace
    size            TEXT NOT NULL DEFAULT 'small',  -- for its next opening, see demos/size.go. Without a word: as it was before there were sizes
    sized           BOOLEAN NOT NULL DEFAULT FALSE  -- whoever wrote it knew that an iPhone has a choice: see demos.Size.On
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_phones_workspace ON build_gateway_phones (workspace_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_phones_due ON build_gateway_phones (id) WHERE deleted_at IS NOT NULL OR NOT stays OR NOT app_kept;
`+dataSchema)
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

	// Of its newest opening: the machine has begun with the data, and has said that nothing more comes.
	begun, done bool
	why         string
}

const columns = `id, workspace_id, name, app, platform, build_id, link_id, stays, opening, demo_id, created_at, deleted_at, version, version_before, begun, done, why,
  saved_at, bytes, before_saved_at, before_bytes, unpaid_since, with_key, size, sized`

// table is that of the phones, with the newest opening of each and what is kept of its data.
const table = `(SELECT p.*, o.key_sha256 IS NOT NULL AS begun, o.done_at IS NOT NULL AS done, COALESCE(o.why, '') AS why,
       v.saved_at, v.size AS bytes, b.saved_at AS before_saved_at, b.size AS before_bytes
  FROM build_gateway_phones p
  LEFT JOIN build_gateway_phone_openings o ON o.phone_id = p.id AND o.number = p.opening
  LEFT JOIN build_gateway_phone_files v ON v.phone_id = p.id AND v.version = p.version
  LEFT JOIN build_gateway_phone_files b ON b.phone_id = p.id AND b.version = p.version_before) AS phone`

func scan(r pgx.CollectableRow) (p row, err error) {
	var version, before int64
	var savedAt, beforeAt *time.Time
	var bytes, beforeBytes *int64
	var sized bool
	err = r.Scan(&p.ID, &p.workspace, &p.Name, &p.App, &p.Platform, &p.BuildID, &p.link, &p.Stays, &p.opening, &p.demo, &p.CreatedAt, &p.deletedAt, &version, &before, &p.begun, &p.done, &p.why,
		&savedAt, &bytes, &beforeAt, &beforeBytes, &p.UnpaidSince, &p.WithKey, &p.Size, &sized)
	p.Size = p.Size.On(p.Platform, sized)
	if savedAt != nil {
		p.Data = &Kept{Version: version, SavedAt: *savedAt, Bytes: *bytes}
	}
	if beforeAt != nil {
		p.Before = &Kept{Version: before, SavedAt: *beforeAt, Bytes: *beforeBytes}
	}
	return p, err
}

// oneMoment is how phones are read: a phone, its apps and its opening stand in several tables, and a machine that is done changes them
// all in one step. Seen half before that and half after it, the phone would say that what was just saved is lost.
var oneMoment = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

// rows reads phones, and asks the demos where their openings stand. over says that a temporary one has had its opening.
func (s *Service) rows(ctx context.Context, where string, args ...any) (all []row, over map[string]bool, err error) {
	var apps map[string][]demos.OwnedApp
	var stands map[string]demos.Stand
	if err = pgx.BeginTxFunc(ctx, s.pool, oneMoment, func(tx pgx.Tx) error {
		found, err := tx.Query(ctx, `SELECT `+columns+` FROM `+table+` WHERE `+where, args...)
		if err != nil {
			return err
		}
		if all, err = pgx.CollectRows(found, scan); err != nil {
			return err
		}
		var ids, links []string
		for _, p := range all {
			if links = append(links, p.link); p.demo != nil {
				ids = append(ids, *p.demo)
			}
		}
		if apps, err = s.demos.AppsOf(ctx, tx, links); err != nil {
			return err
		}
		stands, err = s.demos.StandOf(ctx, tx, ids)
		return err
	}); err != nil {
		return nil, nil, err
	}
	over = map[string]bool{}
	for i := range all {
		p := &all[i]
		p.State, p.Keeps, p.Whole, p.Apps = Paused, p.Stays && s.keeps(p.Platform), p.Stays && s.demos.Whole(p.Platform), apps[p.link]
		if p.Apps == nil {
			p.Apps = []demos.OwnedApp{} // the page hears a list, and no null
		}
		if p.demo != nil {
			stand, known := stands[*p.demo] // an old one is forgotten after 90 days
			switch {
			case known && stand.State.State != demos.Ended:
				p.State, p.Opening = Running, &Opening{Number: p.opening, Stand: stand}
				for i := range p.Apps {
					if a := &p.Apps[i]; stand.Waits(*a) {
						a.Waits, a.Runs = true, stand.Runs(*a)
					}
				}
			case known && stand.EndedAt != nil:
				p.Last = &Last{At: *stand.EndedAt, Reason: stand.Reason, Away: stand.Away}
			}
			if stand.SavesUntil != nil {
				p.State, p.SavesUntil = Saving, stand.SavesUntil
			}
			over[p.ID] = !p.Stays && p.State != Running
		}
		if p.State == Paused && p.begun {
			p.Trouble = p.why
			if p.why == "" && !p.done {
				p.Trouble = cutOff
			}
		}
		if p.deletedAt != nil {
			gone := p.deletedAt.Add(KeepDeleted)
			p.State, p.Opening, p.SavesUntil, p.GoneAt = Deleted, nil, nil, &gone
		}
	}
	return all, over, nil
}

// find returns a phone of the workspace. Whoever asks for the phone of another one hears that there is none, and so does a key that asks
// for the phone of a person.
func (s *Service) find(ctx context.Context, workspaceID, id string) (*row, error) {
	all, over, err := s.rows(ctx, `id = $1 AND workspace_id = $2 AND (deleted_at IS NULL OR deleted_at > now() - $3::interval) AND (with_key OR NOT $4)`,
		id, workspaceID, KeepDeleted, s.ofKeys)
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
	s.dates(ctx, workspaceID, &p.Phone)
	return &p.Phone, nil
}

// dates says of an app of which an older build runs when both builds came: their files often have the same name. One that nobody can find has
// no date, and nothing fails by that.
func (s *Service) dates(ctx context.Context, workspaceID string, p *Phone) {
	when := func(id string) *time.Time {
		b, err := s.builds.Get(ctx, workspaceID, id)
		if err != nil {
			return nil
		}
		return cmp.Or(b.FinishedAt, &b.SubmittedAt)
	}
	for i := range p.Apps {
		if a := &p.Apps[i]; a.Runs != nil {
			a.At, a.Runs.At = when(a.BuildID), when(a.Runs.BuildID)
		}
	}
}

// List returns the phones of a workspace, the newest first, and the deleted ones that can still be brought back
// behind all others.
func (s *Service) List(ctx context.Context, workspaceID string) ([]Phone, error) {
	all, over, err := s.rows(ctx, `workspace_id = $1 AND (deleted_at IS NULL OR deleted_at > now() - $2::interval) AND (with_key OR NOT $3)
 ORDER BY deleted_at IS NOT NULL, deleted_at DESC, created_at DESC, id`, workspaceID, KeepDeleted, s.ofKeys)
	if err != nil {
		return nil, err
	}
	phones := []Phone{}
	for _, p := range all {
		if !over[p.ID] {
			s.dates(ctx, workspaceID, &p.Phone)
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
	// BuildID is the build with its first app. Empty: it has none, and Platform says which phone it is.
	BuildID string `json:"build_id"`
	// Artifact names the result with the app. It may be empty if there is only one.
	Artifact string `json:"artifact"`
	Platform string `json:"platform"`
	// Size: small, normal, large or tablet. Empty: the usual one.
	Size demos.Size `json:"size"`
	// Name is what its owner calls it. Empty: see ownName. A phone with one app and nothing else is called as that.
	Name string `json:"name"`
	// Temporary: it is gone after its first opening.
	Temporary bool `json:"temporary"`
	// User is who makes it. A Mac of his own costs him nothing.
	User string `json:"user"`
}

// Make makes a phone with the app of a finished build, or without any. It is not opened by that.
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
	also := func(tx pgx.Tx, l *demos.Link) error {
		if l.Platform == builds.PlatformIOS && !s.iphones[workspaceID] {
			return ErrIPhone
		}
		size, err := demos.SizeOf(l.Platform, n.Size)
		if err != nil {
			return err
		}
		if name == "" {
			name = l.App
			if s.demos.Whole(l.Platform) {
				if name, err = ownName(ctx, tx, workspaceID, l.Platform); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays, with_key, size, sized) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, TRUE)`,
			id, workspaceID, name, l.App, l.Platform, l.BuildID, l.ID, !n.Temporary, s.ofKeys, size); err != nil {
			return err
		}
		return s.many(ctx, tx, workspaceID)
	}
	var link *demos.Link
	var err error
	if n.BuildID == "" && n.Artifact == "" && n.Platform != "" {
		link, err = s.demos.CreateBare(ctx, owner, n.Platform, also)
	} else {
		link, err = s.demos.CreateOwned(ctx, owner, n.BuildID, n.Artifact, also)
	}
	if err != nil {
		return nil, err
	}
	if err := s.keepApps(context.WithoutCancel(ctx), id, link.ID); err != nil {
		s.log.WarnContext(ctx, "the app of a new phone is not kept, so it is taken back", "phone_id", id, "err", err)
		// Whoever has opened it already, in another window, keeps it.
		if undo := s.erase(context.WithoutCancel(ctx), id, link.ID, `opening = 0`); undo != nil {
			s.log.WarnContext(ctx, "a phone without its app is still there", "phone_id", id, "err", undo)
		}
		return nil, err
	}
	s.log.InfoContext(ctx, "phone made", "phone_id", id, "build_id", link.BuildID, "workspace_id", workspaceID, "stays", !n.Temporary)
	return s.Get(ctx, workspaceID, id)
}

// ownName is what a phone is called until its owner calls it something else: "My iPhone", and the next one "My iPhone 2".
func ownName(ctx context.Context, tx pgx.Tx, workspaceID, platform string) (string, error) {
	kind := "My iPhone"
	if platform == builds.PlatformAndroid {
		kind = "My Android phone"
	}
	var taken []string // also by a deleted one, which can come back
	if err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT name FROM build_gateway_phones WHERE workspace_id = $1)`, workspaceID).Scan(&taken); err != nil {
		return "", err
	}
	name := kind
	for n := 2; slices.Contains(taken, name); n++ {
		name = fmt.Sprintf("%s %d", kind, n)
	}
	return name, nil
}

// NewApp is one more app for a phone that is there already, as NewPhone names its first one.
type NewApp struct {
	BuildID  string `json:"build_id"`
	Artifact string `json:"artifact"`
}

// AddApp puts one more app on a phone, or a new build of one that it has: what is saved of that stays. A phone that is open
// has it at the next opening.
func (s *Service) AddApp(ctx context.Context, workspaceID, id string, n NewApp) (*Phone, error) {
	return s.withApps(ctx, workspaceID, id, func(p *row) error {
		if !p.Stays {
			return ErrTemporary
		}
		// Until this call has kept the files, Sweep has to do it.
		if err := s.demos.AddApp(ctx, workspaceID, p.link, n.BuildID, n.Artifact, s.oldest(ctx, id, false)); err != nil {
			return err
		}
		s.log.InfoContext(ctx, "phone has another app", "phone_id", id, "build_id", n.BuildID)
		return s.keepApps(context.WithoutCancel(ctx), id, p.link)
	})
}

// RemoveApp takes an app off a phone. What is saved of it goes with the next save.
func (s *Service) RemoveApp(ctx context.Context, workspaceID, id, app string) (*Phone, error) {
	return s.withApps(ctx, workspaceID, id, func(p *row) error {
		return s.demos.RemoveApp(context.WithoutCancel(ctx), p.link, app, s.oldest(ctx, id, true))
	})
}

func (s *Service) withApps(ctx context.Context, workspaceID, id string, f func(*row) error) (*Phone, error) {
	p, err := s.find(ctx, workspaceID, id)
	switch {
	case err != nil:
		return nil, err
	case p.State == Deleted:
		return nil, ErrDeleted
	}
	if err := f(p); err != nil {
		return nil, err
	}
	return s.Get(ctx, workspaceID, id)
}

// oldest writes down the app that a phone has now where it had only one. kept is whether all of its apps are kept as before.
func (s *Service) oldest(ctx context.Context, id string, kept bool) demos.Also {
	return func(tx pgx.Tx, a demos.OwnedApp) error {
		tag, err := tx.Exec(ctx, `UPDATE build_gateway_phones SET app = $2, build_id = $3, app_kept = app_kept AND $4 WHERE id = $1`, id, a.App, a.BuildID, kept)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrNoPhone
		}
		return err
	}
}

func (s *Service) keepApps(ctx context.Context, id, link string) error {
	ctx, cancel := context.WithTimeout(ctx, sweepWait)
	defer cancel()
	seen, err := s.demos.KeepApps(ctx, link)
	if err != nil && !errors.Is(err, demos.ErrAppGone) {
		return err
	}
	return errors.Join(err, s.lookedAfter(ctx, id, link, seen))
}

var errAnother = errors.New("phones: another app has come meanwhile")

// lookedAfter writes down that the files of all apps were looked after, unless another app has come meanwhile: that is for whoever has
// added it, or for the next sweep.
func (s *Service) lookedAfter(ctx context.Context, id, link string, seen []string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The row before the look: AddApp writes it, too, in the same step in which the app gets on the list.
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_phones SET app_kept = TRUE WHERE id = $1`, id); err != nil {
			return err
		}
		apps, err := s.demos.AppsOf(ctx, tx, []string{link})
		if err == nil && slices.ContainsFunc(apps[link], func(a demos.OwnedApp) bool { return !slices.Contains(seen, a.BuildID) }) {
			err = errAnother
		}
		return err
	})
	if errors.Is(err, errAnother) {
		return nil
	}
	return err
}

// Choice is what somebody may say when he opens a phone. Without a word it goes on from the last save.
type Choice struct {
	// User is who opens it. "" is whoever made the phone.
	User string `json:"user"`
	// Version is Data.Version or Before.Version, after a machine could not read the last one.
	Version int64 `json:"version"`
	// Now: he does not wait for a Mac that may still save (Phone.SavesUntil). What it has not saved yet is lost then.
	Now bool `json:"now"`
	// IdleSeconds pauses it when nobody has touched it for so long. 0: nobody sets a limit for a person. It counts for a phone that is open
	// already, too: the last one who opens it says it.
	IdleSeconds int `json:"-"`
}

// Open begins an opening of the phone, or returns the one that goes on: fresh says which. It has the key for the page.
func (s *Service) Open(ctx context.Context, workspaceID, id string, c Choice) (d *demos.Started, fresh bool, err error) {
	p, err := s.find(ctx, workspaceID, id)
	switch {
	case err != nil:
		return nil, false, err
	case p.State == Deleted:
		return nil, false, ErrDeleted
	case p.State != Running && p.Platform == builds.PlatformIOS && !s.iphones[workspaceID]:
		return nil, false, ErrIPhone
	}
	d, fresh, err = s.demos.StartOwned(ctx, p.link, demos.Opening{Phone: id, Size: p.Size, Key: s.viewerKey, Person: c.User, Now: c.Now, IdleSeconds: c.IdleSeconds, KeepIdle: p.WithKey && !s.ofKeys, Also: func(tx pgx.Tx, demo string) (string, error) {
		return s.begin(ctx, tx, id, demo, c)
	}})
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

// Tell lets this person have a mail when the phone begins, for which no Mac is connected now.
func (s *Service) Tell(ctx context.Context, workspaceID, id, user string) error {
	p, err := s.find(ctx, workspaceID, id)
	if err != nil {
		return err
	}
	return s.demos.TellOwned(ctx, p.link, user)
}

// Change gives a phone another name, another size for its next opening, or both. What is empty stays as it is.
func (s *Service) Change(ctx context.Context, workspaceID, id, name string, size demos.Size) (*Phone, error) {
	if name != "" || size == "" {
		var err error
		if name, err = nameOf(name); err != nil {
			return nil, err
		}
	}
	if size != "" {
		p, err := s.find(ctx, workspaceID, id)
		if err != nil {
			return nil, err
		}
		if size, err = demos.SizeOf(p.Platform, size); err != nil {
			return nil, err
		}
		if p.Stays && size != p.Size && !s.resizeKept {
			// Resizing a phone that stays reshapes a home screen that already holds apps, files, settings and icons.
			// It is withheld until the Mac trial iphone-sizes-1 proves they survive the reshape (Refs #1062 rollout).
			return nil, ErrResizeKept
		}
	}
	if _, err := s.pool.Exec(ctx, `
UPDATE build_gateway_phones SET name = COALESCE(NULLIF($3, ''), name), size = COALESCE(NULLIF($4, ''), size), sized = sized OR $4 <> ''
 WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`, id, workspaceID, name, size); err != nil {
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
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		back, err := tx.Exec(ctx, `
UPDATE build_gateway_phones SET deleted_at = NULL WHERE id = $1 AND workspace_id = $2 AND deleted_at > now() - $3::interval`, id, workspaceID, KeepDeleted)
		if err != nil || back.RowsAffected() == 0 {
			return err
		}
		return s.many(ctx, tx, workspaceID)
	}); err != nil {
		return nil, err
	}
	return s.Get(ctx, workspaceID, id)
}

// many refuses one more phone. Whoever deletes one has room for another at once: a deleted one does not count, but there is
// an end to them too. The phones of programs and those of people count apart: a program that makes one for each run and deletes it uses up
// nobody else's.
func (s *Service) many(ctx context.Context, tx pgx.Tx, workspaceID string) error {
	var there, all int
	if err := tx.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE deleted_at IS NULL), count(*) FROM build_gateway_phones WHERE workspace_id = $1 AND with_key = $2`, workspaceID, s.ofKeys).Scan(&there, &all); err != nil {
		return err
	}
	if there > mostPhones || all > 5*mostPhones {
		return ErrMany
	}
	return nil
}

var errStays = errors.New("phones: somebody has brought it back meanwhile")

// erase removes a phone for good, if due is still true for it then, and lets go of its app.
func (s *Service) erase(ctx context.Context, id, link, due string) error {
	err := s.demos.EndOwned(ctx, link, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM build_gateway_phones WHERE id = $1 AND (`+due+`)`, id)
		if err == nil && tag.RowsAffected() == 0 {
			err = errStays
		}
		if err == nil {
			// The key of its data went with the row. What the store has, sweepData deletes.
			_, err = tx.Exec(ctx, `DELETE FROM build_gateway_phone_openings WHERE phone_id = $1`, id)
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

// EraseWorkspace removes all phones of a workspace for good, also those that could still be brought back: its owner deletes his
// account. What is open ends at once, without a last save. The key of each goes in that moment, so nobody can read any more what
// the store has, and Sweep deletes that within a minute. Before this call the workspace has to be closed, or somebody makes the
// next phone meanwhile. After an error it is called again, and where there is no phone it does nothing.
func (s *Service) EraseWorkspace(ctx context.Context, workspaceID string) error {
	found, err := s.pool.Query(ctx, `SELECT id, link_id FROM build_gateway_phones WHERE workspace_id = $1 ORDER BY id`, workspaceID)
	if err != nil {
		return err
	}
	type phone struct{ ID, Link string }
	all, err := pgx.CollectRows(found, pgx.RowToStructByPos[phone])
	if err != nil {
		return err
	}
	var failed error
	for _, p := range all {
		failed = errors.Join(failed, s.erase(ctx, p.ID, p.Link, `true`))
	}
	return failed
}

// longGone is what the table says of a phone whose days to be brought back are over.
var longGone = fmt.Sprintf(`deleted_at < now() - interval '%d seconds'`, int(KeepDeleted.Seconds()))

// Sweep removes what is over: deleted phones that nobody has brought back, and temporary ones that had their opening or
// were never opened. And it keeps the apps of phones where that has not worked yet. Every pod runs it, and all of it may
// be repeated. A phone that stays goes only days after its owner has deleted it, whatever has happened to its apps.
func (s *Service) Sweep(ctx context.Context) error {
	return errors.Join(s.sweepPhones(ctx), s.sweepData(ctx), s.sweepStorage(ctx))
}

func (s *Service) sweepPhones(ctx context.Context) error {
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

// keepAgain keeps the apps of a phone that is still there. When the files of all of them are gone nothing is left to keep. The
// phone is not touched by that: its card names them, and with a new file it goes on with all that is saved in it.
func (s *Service) keepAgain(ctx context.Context, p row) error {
	var due bool
	err := s.pool.QueryRow(ctx, `SELECT NOT app_kept FROM build_gateway_phones WHERE id = $1`, p.ID).Scan(&due)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !due {
		return nil
	}
	if err == nil {
		err = s.keepApps(ctx, p.ID, p.link)
	}
	if errors.Is(err, demos.ErrAppGone) {
		s.log.WarnContext(ctx, "the files of all apps of a phone are gone", "phone_id", p.ID)
		return nil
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
			s.log.WarnContext(ctx, "phones: not everything was removed or charged, it is tried again", "err", err)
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
