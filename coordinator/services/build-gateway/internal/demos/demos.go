// Package demos lets a person without the phone for it try an app in the browser (ADR 0006,
// and ADR 0007 for Android).
//
// The maker of an app makes a link to a finished build, one for the simulator or an APK. A
// visitor who opens it starts a demo: an order (a build, package builds) with our script, whose
// VM shows the app. This package owns the links, the demos, their limits and their ends. The picture
// and the touches never come here: demo-gateway passes them on, and tells what it sees
// with [Service.Hold].
//
// The state is in PostgreSQL, and every step is one that may be repeated, so any number
// of pods can run [Service.Round]. Times are those of the database.
package demos

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// Builds is what this package needs of builds.Service.
type Builds interface {
	Closed(ctx context.Context, workspaceID string) (bool, error)
	Get(ctx context.Context, workspaceID, id string) (*builds.Build, error)
	Views(ctx context.Context, bs ...*builds.Build) []*builds.View
	OpenResult(ctx context.Context, workspaceID, id, name string) (*builds.Artifact, io.ReadSeekCloser, error)
	Keep(ctx context.Context, id string, until *time.Time) error
	Submit(ctx context.Context, workspaceID, userID, plan string, req builds.SubmitRequest) (*builds.Build, error)
	Renew(ctx context.Context, b *builds.Build) (builds.Quota, error)
	PutDemoSource(ctx context.Context, workspaceID, id, sum string, size int64, body io.Reader) (*builds.Build, error)
	Cancel(ctx context.Context, workspaceID, id, reason string) (*builds.Build, error)
}

// Status is where a demo stands.
type Status string

const (
	Waiting  Status = "waiting"  // in the line, or its order waits for a Mac
	Starting Status = "starting" // a Mac has begun, there is no picture yet
	Running  Status = "running"
	Ended    Status = "ended"
)

// Reason is the one word that says how a demo ended.
type Reason string

const (
	EndedByVisitor Reason = "ended_by_visitor"
	Left           Reason = "left"           // the visitor went while he was in the line, or never came
	Idle           Reason = "idle"           // no touch and no key for as long as the maker of the link says
	EndedByMaker   Reason = "ended_by_maker" // this phone alone; his link goes on
	Paused         Reason = "paused"         // by the owner of a phone that stays, see owned.go
	TimeOver       Reason = "time_over"      // it ran as long as the maker of the link lets one run
	DeviceLost     Reason = "device_lost"    // the machine is gone, or its Mac
	StartFailed    Reason = "start_failed"   // no picture came
	NoMachine      Reason = "no_machine"     // no Mac took the order in time
	NoCredit       Reason = "no_credit"      // the maker of the link cannot pay for the machine
	NoRoom         Reason = "no_room"        // the files of whoever pays take up all of his room
	AppGone        Reason = "app_gone"       // the file of an app of a whole phone is not there any more
	LinkEnded      Reason = "link_ended"     // by the maker of the app
	SwitchedOff    Reason = "switched_off"   // by an operator, for all
	Interrupted    Reason = "interrupted"    // no pod has the session any more, and the device cannot come back
	Moving         Reason = "moving"         // its Mac is needed: its owner has changed something there, or an operator updates it (docs/RUNBOOKS.md, 7.6)
)

// ofRelay are the reasons that demo-gateway may give: what it alone sees.
var ofRelay = map[Reason]bool{EndedByVisitor: true, Left: true, Idle: true, TimeOver: true, DeviceLost: true}

// givenBack: the link gets its start back, if there was no picture. Only for what neither a
// visitor nor the app can bring about again and again: else one link could use the minutes of
// its maker without end, or all his starts of a day. A broken app ends as DeviceLost or
// StartFailed, a maker without room as NoRoom, and one who cannot pay as NoCredit, within seconds.
var givenBack = map[Reason]bool{NoMachine: true, SwitchedOff: true, Interrupted: true}

// failedStarts in a row end a link: each takes a Mac for minutes that nobody pays, and a visitor cannot
// know that the next start will fail too.
const failedStarts = 3

// Refusal is an answer to somebody who may not do what he asks for.
type Refusal struct {
	Code string
	Text string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Text }

var (
	ErrOff         = &Refusal{"switched_off", "demos are switched off here at the moment"}
	ErrNoLink      = &Refusal{"link_unknown", "there is no demo behind this link"}
	ErrLinkExpired = &Refusal{"link_expired", "this link is over"}
	ErrNoStart     = &Refusal{"app_does_not_start", "the app did not start three times in a row, so its link has ended"}
	ErrLinkUsedUp  = &Refusal{"link_used_up", "this link has been started as often as it may be"}
	ErrRunning     = &Refusal{"already_running", "somebody is using this link at the moment"}
	ErrWorkspace   = &Refusal{"too_many_for_workspace", "too many demos of this maker are running"}
	ErrManyStarts  = &Refusal{"too_many_starts", "too many phones were started in the last 24 hours and hardly used"}
	ErrBusy        = &Refusal{"busy", "too many people are trying apps at the moment"}
	ErrAppGone     = &Refusal{"app_gone", "the app is not kept any more"}
	ErrNoApp       = &Refusal{"no_app", "no result of this build is an app for the simulator"}
	errNoAPK       = &Refusal{"no_app", "no result of this build is an APK"}
	ErrBuildOpen   = &Refusal{"build_not_ready", "the build has not succeeded"}
	ErrManyLinks   = &Refusal{"too_many_links", "the build has enough links; end one of them first"}
	ErrOneLink     = &Refusal{"one_at_a_time", "another link of yours is being made at the moment, try again"}
	ErrTooLarge    = &Refusal{"app_too_large", "the app is too large for a demo"}
	ErrNoDemo      = &Refusal{"not_found", "there is no such demo"}
	ErrOver        = &Refusal{"over", "the demo is over"}
	ErrLost        = &Refusal{"lost", "another pod has the demo by now"}
	ErrSpent       = &Refusal{"key_spent", "the demo has its device already"}
	// ErrSaving is for a phone that stays, see StartOwned.
	ErrSaving = &Refusal{"saving", "the phone is being saved; it can be opened as soon as that is done"}

	// ErrRealIPhone is for a file that somebody has sent from his own device, see Look.
	ErrRealIPhone = &Refusal{"app_for_real_iphone", "the app was built for real iPhones; a phone in the browser needs the version for the simulator"}

	// For Android.
	ErrWrongProcessor = &Refusal{"app_wrong_processor", "the app has native code, but none for arm64-v8a, the processor of the phone"}
	ErrNeedsNewer     = &Refusal{"app_needs_newer_android", "the app needs a newer Android than 14, the one of the phone"}
	// The phone would refuse these as well, but only when it is opened.
	errNoCode = &Refusal{ErrNoApp.Code, "the app has no code (classes.dex), and its manifest does not say so (android:hasCode=\"false\"): Android installs no such app"}
	errPacked = &Refusal{ErrNoApp.Code, "the app has its resources.arsc compressed or not at a multiple of 4 bytes, and Android installs no such app made for Android 11 or later: build it with zipalign"}
	errNoIcon = &Refusal{ErrNoApp.Code, "the app has no screen that an icon opens (an activity with MAIN and LAUNCHER), so nobody could open it on the phone"}
)

// Limits of demos. A 0 stands for "not set" and takes the default. They protect the machines, and
// none of them ends a phone that shows its picture: that runs until somebody ends it, or until a
// limit that its own maker has set, see OwnLimits. None of them counts the
// address of a visitor: our entries hide it, so all visitors can come with the same one,
// and a limit on it would let one of them shut out the others.
type Limits struct {
	LinksPerBuild   int
	OpenPerSpace    int           // of a workspace, and also of a person, see person
	Open            int           // in all, those that wait included
	OwnedPerSpace   int           // open phones of a workspace, and also of a person: one place fewer than Orders, see owned.go
	Orders          int           // at a time
	Calls           int           // of visitors that use the database at a time, in one pod
	App             int64         // bytes of the app
	Apps            int64         // bytes of all apps of one phone together, when it has several: with Android they are in each save of its data
	WaitFor         time.Duration // for a turn and a Mac, while a connected one could run it
	StartWithin     time.Duration // from the begin on the Mac to the first picture
	FreeStarts      time.Duration // in 24 hours, of a workspace, and also of a person: see freeStarts
	VisitorAway     time.Duration // while he is in the line, see expire
	Lease           time.Duration
	SaveWithin      time.Duration // after the end, for a machine with the data of a phone, see owned.go
	KeepStatistics  time.Duration
	claim, tidyRest time.Duration
	step            time.Duration // of a round
	settle          time.Duration // after a start, or after the database was away, see expire
}

func (l Limits) orDefaults() Limits {
	return Limits{
		LinksPerBuild: cmp.Or(l.LinksPerBuild, 5), OpenPerSpace: cmp.Or(l.OpenPerSpace, 2),
		Open: cmp.Or(l.Open, 20), OwnedPerSpace: cmp.Or(l.OwnedPerSpace, max(1, l.Orders-1)), Orders: cmp.Or(l.Orders, 1), Calls: cmp.Or(l.Calls, 4), App: cmp.Or(l.App, 250<<20), Apps: cmp.Or(l.Apps, 150<<20),
		WaitFor: cmp.Or(l.WaitFor, 30*time.Minute), StartWithin: cmp.Or(l.StartWithin, 15*time.Minute), FreeStarts: cmp.Or(l.FreeStarts, time.Hour),
		VisitorAway: cmp.Or(l.VisitorAway, 5*time.Minute), Lease: cmp.Or(l.Lease, 30*time.Second),
		SaveWithin:     cmp.Or(l.SaveWithin, 10*time.Minute),
		KeepStatistics: cmp.Or(l.KeepStatistics, 90*24*time.Hour),
		claim:          cmp.Or(l.claim, 5*time.Minute), tidyRest: cmp.Or(l.tidyRest, time.Hour),
		step: cmp.Or(l.step, 30*time.Second), settle: cmp.Or(l.settle, 2*time.Minute),
	}
}

// Options of New.
type Options struct {
	Pool   *pgxpool.Pool
	Builds Builds
	Logger *slog.Logger
	// On is the switch for the whole function. Off: nothing starts, and what runs ends.
	On bool
	// PageURL is the page that a visitor opens, DeviceURL the base for the device's socket
	// (wss://host).
	PageURL, DeviceURL string
	// Kit is the program of the device, a tar.gz with run.sh at its top.
	Kit []byte
	// KitAndroid is the one for apps for Android. Without it there are no demos of those.
	KitAndroid []byte
	// Direct lets a visitor and his machine look for a direct way to each other, with the servers in
	// Stun (host:port), which see the addresses of both. The owner of a Mac has a switch of his own.
	Direct bool
	Stun   []string
	// Whole are the platforms whose phones their owners get as a whole, with a home screen and several apps. On another one such
	// a phone opens like that of a visitor, with its oldest app and nothing else of the phone.
	Whole  []string
	Limits Limits
}

// The servers in Stun: each more costs every visitor and every machine a few packets, and some time.
const mostStun = 4

var isServer = regexp.MustCompile(`^([A-Za-z0-9.-]{1,253}|\[[0-9A-Fa-f:.]{2,45}\]):([0-9]{1,5})$`).FindStringSubmatch

func checkStun(servers []string) error {
	if len(servers) == 0 || len(servers) > mostStun {
		return fmt.Errorf("demos: the direct way needs 1 to %d STUN servers", mostStun)
	}
	for _, s := range servers {
		m := isServer(s)
		if m == nil {
			return fmt.Errorf("demos: the STUN server %q is not of the form host:port", s)
		}
		if port, _ := strconv.Atoi(m[2]); port < 1 || port > 65535 {
			return fmt.Errorf("demos: the STUN server %q has no such port", s)
		}
	}
	return nil
}

// Service is the owner of links and demos.
type Service struct {
	pool      *pgxpool.Pool
	builds    Builds
	log       *slog.Logger
	on        bool
	whole     []string // see Options
	page      string
	deviceURL string
	kits      map[string][]byte // by the platform of the app, see packKit
	direct    bool
	stun      []string
	limits    Limits
	calls     chan struct{} // a place for each call of a visitor
	waiting   atomic.Int64  // calls of visitors that have or want one
	checks    chan struct{} // a place for each key that demo-gateway asks about, see Hold
	reads     chan struct{} // one: the names of the files in one archive can take 100 MB
	keeping   chan struct{} // one: see keep
	making    sync.Map      // the workspaces for which this pod makes a link at the moment
	tidied    atomic.Int64
	sending   atomic.Int64  // orders that this pod sends at the moment
	next      chan struct{} // something is there for the next round, which then does not wait for its time

	rounds      sync.Mutex
	since, last time.Time // the first and the last round with an answer of the database, see awake
}

// New checks the options. A Service that is off still ends what runs.
func New(o Options) (*Service, error) {
	if o.Pool == nil || o.Builds == nil {
		return nil, errors.New("demos: a database and the builds are needed")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	s := &Service{pool: o.Pool, builds: o.Builds, log: o.Logger, on: o.On, whole: o.Whole, limits: o.Limits.orDefaults()}
	s.calls, s.checks, s.next = make(chan struct{}, s.limits.Calls), make(chan struct{}, 2), make(chan struct{}, 1)
	s.reads, s.keeping = make(chan struct{}, 1), make(chan struct{}, 1)
	if !o.On {
		return s, nil
	}
	for name, u := range map[string]struct{ value, scheme string }{"page": {o.PageURL, "http"}, "device": {o.DeviceURL, "ws"}} {
		p, err := url.Parse(u.value)
		if err != nil || p.Scheme != u.scheme && p.Scheme != u.scheme+"s" || p.Host == "" || p.RawQuery != "" || p.Fragment != "" || p.User != nil {
			return nil, fmt.Errorf("demos: the address of the %s must be %ss://host/path", name, u.scheme)
		}
	}
	s.page, s.deviceURL = o.PageURL, strings.TrimRight(o.DeviceURL, "/")
	raw := map[string][]byte{builds.PlatformIOS: o.Kit}
	if o.KitAndroid != nil {
		raw[builds.PlatformAndroid] = o.KitAndroid
	}
	s.kits = map[string][]byte{}
	for platform, r := range raw {
		kit, err := readKit(r)
		if err == nil {
			s.kits[platform], err = packKit(kit)
		}
		if err != nil {
			return nil, fmt.Errorf("demos: the program of the device for %s: %w", platform, err)
		}
	}
	if o.Direct {
		if err := checkStun(o.Stun); err != nil {
			return nil, err
		}
		s.direct, s.stun = true, slices.Clone(o.Stun)
	}
	return s, nil
}

// EnsureSchema creates what is missing, like store.Postgres.EnsureSchema and under the
// same lock. No table refers to that of the builds: a foreign key would lock it.
func (s *Service) EnsureSchema(ctx context.Context) error {
	// In a transaction of its own: it takes the strongest lock on the table, and with a second one
	// in hand it and a request on another pod could wait for each other.
	_, err := s.pool.Exec(ctx, `ALTER TABLE IF EXISTS build_gateway_demo_links ADD COLUMN IF NOT EXISTS platform TEXT NOT NULL DEFAULT 'ios',
  ADD COLUMN IF NOT EXISTS idle_seconds INT, ADD COLUMN IF NOT EXISTS made_with TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS max_minutes INT, ADD COLUMN IF NOT EXISTS owned BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS size TEXT NOT NULL DEFAULT 'small'`)
	if err != nil {
		return fmt.Errorf("demos: ensure schema: %w", err)
	}
	_, err = s.pool.Exec(ctx, `ALTER TABLE IF EXISTS build_gateway_demos ADD COLUMN IF NOT EXISTS ends_at TIMESTAMPTZ, ADD COLUMN IF NOT EXISTS moves_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS ends_why TEXT NOT NULL DEFAULT '', ADD COLUMN IF NOT EXISTS data_url TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS data_key_sha256 BYTEA, ADD COLUMN IF NOT EXISTS saves BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS again_key_sha256 BYTEA, ADD COLUMN IF NOT EXISTS apps JSONB,
  ADD COLUMN IF NOT EXISTS phone_id TEXT NOT NULL DEFAULT '', ADD COLUMN IF NOT EXISTS size TEXT NOT NULL DEFAULT 'small',
  ADD COLUMN IF NOT EXISTS sized BOOLEAN NOT NULL DEFAULT FALSE, ADD COLUMN IF NOT EXISTS none_can BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS could_run TEXT NOT NULL DEFAULT '', ADD COLUMN IF NOT EXISTS none_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS tell TEXT NOT NULL DEFAULT ''`)
	if err != nil {
		return fmt.Errorf("demos: ensure schema: %w", err)
	}
	_, err = s.pool.Exec(ctx, `ALTER TABLE IF EXISTS build_gateway_demo_link_apps ADD COLUMN IF NOT EXISTS why TEXT NOT NULL DEFAULT ''`)
	if err != nil {
		return fmt.Errorf("demos: ensure schema: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_demo_links (
    id                TEXT PRIMARY KEY,
    reference_sha256  BYTEA NOT NULL UNIQUE,
    build_id          TEXT NOT NULL,
    workspace_id      TEXT NOT NULL,
    made_by           TEXT NOT NULL,
    made_with         TEXT NOT NULL DEFAULT '', -- the name of his key, which pays: see payer
    artifact          TEXT NOT NULL,
    app               TEXT NOT NULL,
    platform          TEXT NOT NULL DEFAULT 'ios',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at        TIMESTAMPTZ NOT NULL,
    starts_left       INT NOT NULL CHECK (starts_left >= 0),
    failed_starts     INT NOT NULL DEFAULT 0, -- in a row
    ended_at          TIMESTAMPTZ,
    ended_why         TEXT NOT NULL DEFAULT '', -- '': by its maker
    idle_seconds      INT,          -- NULL: a phone may stand untouched
    max_minutes       INT,          -- NULL: a phone runs as long as its owner can pay for it
    owned             BOOLEAN NOT NULL DEFAULT FALSE, -- it belongs to a phone that stays: see owned.go
    size              TEXT NOT NULL DEFAULT 'small' -- of the phones for its visitors, see size.go. Without a word: as they were before there were sizes
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demo_links_build ON build_gateway_demo_links (build_id);

-- The apps of an owned link, see apps.go. The link itself has the oldest one.
CREATE TABLE IF NOT EXISTS build_gateway_demo_link_apps (
    id                TEXT PRIMARY KEY,
    link_id           TEXT NOT NULL REFERENCES build_gateway_demo_links (id) ON DELETE CASCADE,
    build_id          TEXT NOT NULL,
    artifact          TEXT NOT NULL,
    app               TEXT NOT NULL,
    app_id            TEXT NOT NULL,   -- what the app itself calls itself, '': nobody can read it
    bytes             BIGINT NOT NULL,
    not_installed     BOOLEAN NOT NULL DEFAULT FALSE, -- at the last opening
    why               TEXT NOT NULL DEFAULT '',       -- in the words of the machine, '': it did not say
    added_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demo_link_apps_link ON build_gateway_demo_link_apps (link_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demo_link_apps_build ON build_gateway_demo_link_apps (build_id);

CREATE TABLE IF NOT EXISTS build_gateway_demos (
    id                 TEXT PRIMARY KEY,
    link_id            TEXT NOT NULL REFERENCES build_gateway_demo_links (id) ON DELETE CASCADE,
    workspace_id       TEXT NOT NULL,
    person             TEXT NOT NULL, -- who made its link: see person. Of an owned one: who opened it
    viewer_key_sha256  BYTEA NOT NULL,
    device_key_sha256  BYTEA,
    again_key_sha256   BYTEA, -- with this one the device comes back. NULL: it cannot
    status             TEXT NOT NULL DEFAULT 'waiting',
    reason             TEXT NOT NULL DEFAULT '',
    order_id           TEXT,
    builds_before      INT, -- how many builds its order waits for. NULL: not known
    builds_before_next INT, -- and how many a later order would wait for
    none_can           BOOLEAN NOT NULL DEFAULT FALSE, -- its order waits, and no connected Mac can run it
    could_run          TEXT NOT NULL DEFAULT '', -- what kind of computer could. '': none of that kind was here lately
    none_at            TIMESTAMPTZ, -- when that was so for the last time. NULL: it never was
    tell               TEXT NOT NULL DEFAULT '', -- who gets a mail when it begins. '': nobody has asked for one, or it was told
    order_done         BOOLEAN NOT NULL DEFAULT FALSE,
    claimed_until      TIMESTAMPTZ NOT NULL DEFAULT '-infinity', -- a pod makes the order
    refused_at         TIMESTAMPTZ NOT NULL DEFAULT '-infinity', -- its maker had too many builds, or no credit until one ends
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    ordered_at         TIMESTAMPTZ, -- its order has all that it needs
    begun_at           TIMESTAMPTZ, -- a Mac has it
    device_at          TIMESTAMPTZ, -- the device has said hello: its key is spent
    picture_at         TIMESTAMPTZ,
    viewer_seen_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at           TIMESTAMPTZ,
    ends_at            TIMESTAMPTZ, -- if nothing changes. NULL: no end in sight
    ends_why           TEXT NOT NULL DEFAULT '',
    moves_at           TIMESTAMPTZ, -- when it ends because its Mac is needed: see toMove. NULL: it is not
    apps               JSONB, -- of the phone of its owner, as its order has them. NULL: one for visitors, or it has no order yet
    size               TEXT NOT NULL DEFAULT 'small', -- as it was opened: see size.go
    sized              BOOLEAN NOT NULL DEFAULT FALSE, -- whoever wrote it knew that an iPhone has a choice: see Size.On
    -- For a phone that keeps its data, see owned.go.
    phone_id           TEXT NOT NULL DEFAULT '', -- the phone of its owner that this opens: its day decides the price. '': none
    data_url           TEXT NOT NULL DEFAULT '', -- where its machine fetches and saves it. '': it does not
    data_key_sha256    BYTEA,                    -- of the key for that in its order
    saves              BOOLEAN NOT NULL DEFAULT FALSE, -- the machine has the data, and has not said yet that all is saved
    -- The lease of the pod of demo-gateway that has the session. Each taking adds 1 to epoch.
    relay              TEXT NOT NULL DEFAULT '',
    epoch              BIGINT NOT NULL DEFAULT 0,
    lease_until        TIMESTAMPTZ NOT NULL DEFAULT '-infinity'
);
-- When nobody could use a phone, because the line of its machine was broken: see Gap.
CREATE TABLE IF NOT EXISTS build_gateway_demo_gaps (
    demo_id            TEXT NOT NULL REFERENCES build_gateway_demos (id) ON DELETE CASCADE,
    lost_at            TIMESTAMPTZ NOT NULL,
    back_at            TIMESTAMPTZ, -- NULL: it is away
    PRIMARY KEY (demo_id, lost_at)
);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demos_open ON build_gateway_demos (created_at) WHERE status <> 'ended' OR NOT order_done;
CREATE INDEX IF NOT EXISTS idx_build_gateway_demos_link ON build_gateway_demos (link_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demos_order ON build_gateway_demos (order_id);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demos_created ON build_gateway_demos (created_at);
CREATE INDEX IF NOT EXISTS idx_build_gateway_demos_picture ON build_gateway_demos (picture_at) WHERE picture_at IS NOT NULL;
`)
	if err != nil {
		return fmt.Errorf("demos: ensure schema: %w", err)
	}
	return nil
}

// enter takes a place for a call of a visitor. Strangers share a few connections to the
// database, so that however many they are, the builds have the others. Not all of them wait: each
// takes memory of the program that has the builds, for 3 s when the database is slow. But as many
// as get their turn in that time: whoever is turned away at once is back at once, and then only
// chance lets somebody with a real link in.
func (s *Service) enter(ctx context.Context) (leave func(), err error) {
	if s.waiting.Add(1) > int64(waitPerCall*s.limits.Calls) {
		s.waiting.Add(-1)
		return nil, ErrBusy
	}
	free, err := place(ctx, s.calls)
	if err != nil {
		s.waiting.Add(-1)
		return nil, err
	}
	return func() { free(); s.waiting.Add(-1) }, nil
}

const waitPerCall = 500

// place waits up to 3 s for one of the places.
func place(ctx context.Context, places chan struct{}) (leave func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case places <- struct{}{}:
		return func() { <-places }, nil
	case <-ctx.Done():
		return nil, ErrBusy
	}
}

// newKey returns 256 random bits as 43 letters, and what is stored of them. A hash
// without a salt is enough: nobody can guess such a key.
func newKey() (key string, hash []byte) {
	var b [32]byte
	_, _ = rand.Read(b[:]) // it never fails
	key = base64.RawURLEncoding.EncodeToString(b[:])
	return key, hashOf(key)
}

func hashOf(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// isKey is asked before the database is.
func isKey(key string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(key)
	return err == nil && len(b) == 32
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// oneAtATime runs f in a transaction that no other start and no other promotion shares,
// in any pod: they count, and two of them must not both get the last place.
func (s *Service) oneAtATime(ctx context.Context, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-demos', 0))`); err != nil {
			return err
		}
		return f(tx)
	})
}

// end is the one way in which a demo ends. The first reason stays. The order is stopped
// by Round.
func end(ctx context.Context, tx pgx.Tx, id string, why Reason) error {
	var link string
	var pictured, begun bool
	err := tx.QueryRow(ctx, `
UPDATE build_gateway_demos
   SET status = 'ended', reason = $2, ended_at = now(), order_done = order_id IS NULL AND claimed_until < now()
 WHERE id = $1 AND status <> 'ended'
RETURNING link_id, picture_at IS NOT NULL, begun_at IS NOT NULL OR device_at IS NOT NULL`, id, string(why)).Scan(&link, &pictured, &begun)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil {
		// While its machine may still save, the gap stays open: nobody pays for waiting for a Mac that has no line.
		_, err = tx.Exec(ctx, `
UPDATE build_gateway_demo_gaps g SET back_at = GREATEST(g.lost_at, now())
  FROM build_gateway_demos d WHERE d.id = $1 AND g.demo_id = d.id AND g.back_at IS NULL AND NOT d.saves`, id)
	}
	if err != nil {
		return err
	}
	switch {
	case pictured:
		_, err = tx.Exec(ctx, `UPDATE build_gateway_demo_links SET failed_starts = 0 WHERE id = $1`, link)
	case givenBack[why]:
		_, err = tx.Exec(ctx, `UPDATE build_gateway_demo_links SET starts_left = starts_left + 1 WHERE id = $1`, link)
	case begun && (why == StartFailed || why == DeviceLost):
		_, err = tx.Exec(ctx, `
UPDATE build_gateway_demo_links
   SET failed_starts = failed_starts + 1,
       ended_why = CASE WHEN ended_at IS NULL AND failed_starts + 1 >= $2 THEN $3 ELSE ended_why END,
       ended_at = CASE WHEN failed_starts + 1 >= $2 THEN COALESCE(ended_at, now()) ELSE ended_at END
 WHERE id = $1 AND NOT owned`, link, failedStarts, ErrNoStart.Code)
	}
	return err
}

// End ends a demo that this service itself has to end.
func (s *Service) end(ctx context.Context, id string, why Reason) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.away(ctx, tx, id); err != nil {
			return err
		}
		return end(ctx, tx, id, why)
	})
	if err == nil {
		s.log.Info("demo ended", slog.String("demo_id", id), slog.String("reason", string(why)))
	}
	return err
}
