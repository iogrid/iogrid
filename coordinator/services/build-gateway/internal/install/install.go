// Package install hands a finished app to the phone of the person who made it (ADR 0005).
//
// It makes the one file for the iPhone out of a result of a build, a link to it that works
// once and for a day, and, for that link, a key with which the iPhone fetches the file. The
// link and the key are the whole right: whoever has them needs no account. So they stand in
// no address, no log and no trace, and here only their hashes are kept.
//
// For Android the link gives addresses of the file instead of a key: see android.go.
package install

import (
	"cmp"
	"context"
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
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

const (
	// LinkLife is how long a link can be used. An hour would not do: who installs the first
	// app has to set up the iPhone for it, and that can take an evening.
	LinkLife = 24 * time.Hour
	// Keep is how long an old link still says that it is used or expired, and how long an
	// installation counts without a sign of life. Its file stays as long.
	Keep = 365 * 24 * time.Hour

	// parallel is how many files one replica makes at a time. Each takes up to 70 MB, most of
	// it for the names in the archive.
	parallel = 2
	// makeLimit bounds the work on one file.
	makeLimit = 30 * time.Minute
	// silent is when a file that is being made, and that nobody has touched, belonged to a pod
	// that is gone. A pod touches its own every touchEvery.
	silent = 5 * time.Minute
	// answerLife is how long the reason stays why no file could be made. Then somebody may
	// ask anew.
	answerLife = 10 * time.Minute
	// unclaimed is how long a file stays that no link and no installation needs.
	unclaimed = time.Hour
	// answered is how long a file that is deleted still says why, to whoever waits for it.
	answered = time.Minute
	// strangers is how many calls without an account may ask the database at a time. The others
	// wait for their turn. The database has 10 connections for us, so a flood of links that
	// nobody knows leaves six to those who have an account.
	strangers = 4
	// longest is how long one such question may take, once it has its turn.
	longest = 5 * time.Second
	// mostLinks is how many links of a build a list has.
	mostLinks = 100
)

var touchEvery = 5 * time.Second // a test changes it

var (
	// ErrLinkUnknown: there is no such link, or it is not whole.
	ErrLinkUnknown = errors.New("this link is not known; a part of it may have got lost on the way")
	ErrLinkUsed    = errors.New("this link was used already; it works once")
	ErrLinkExpired = errors.New("this link can no longer be used")
	// ErrLinkReplaced: there is a newer version of the app.
	ErrLinkReplaced = errors.New("the maker has made a newer version of this app, with a new link")
	// ErrLinkWithdrawn: the maker does not want it any more.
	ErrLinkWithdrawn = errors.New("the maker has withdrawn this link")
	// ErrAttempt: a slip of the helper, which would find out only when an answer gets lost.
	ErrAttempt = errors.New(`nothing was used up: "attempt" has to be 43 characters, 32 random bytes in base64url, or has to be left out`)
	// ErrKeyUnknown: the request has no key of an installation.
	ErrKeyUnknown = errors.New("the key of the installation is missing or not known")
	// ErrReplaced: the app was installed again with a newer link.
	ErrReplaced = errors.New("this app was installed again with a newer link; only that one goes on")
	// ErrWithdrawn: the maker does not want the app to go on there.
	ErrWithdrawn = errors.New("the maker has withdrawn this app")
	// ErrFileReplaced: a newer version was ready while somebody waited for this one.
	ErrFileReplaced = errors.New("a newer version of this app was made ready at the same time and has taken its place")
	// ErrNoResult: there is nothing of that name to take back.
	ErrNoResult = errors.New("nothing was taken back")
	// ErrOtherFile: the installation has no file with the SHA-256 that was asked for.
	ErrOtherFile = errors.New("this installation has no such file")
	// ErrEvent: a report that says something else than what we know.
	ErrEvent = errors.New(`"event" has to be "installed" or "renewed"`)

	// ErrMaking: the file is not ready yet.
	ErrMaking = errors.New("the file for the phone is being made; ask again in a few seconds")
	// ErrBusy: the maker has another file that is being made, or waits for its turn.
	ErrBusy = errors.New("another app of yours is being made ready for a phone, or was taken back just now; ask again when that is done")
	// ErrNotFinished: only a build that succeeded has an app.
	ErrNotFinished = errors.New("only a build that has succeeded can be installed")
	// ErrNoApp: nothing that the build returned has an app in it.
	ErrNoApp = errors.New(`the build returned no app: its results need an .xcarchive, an .ipa or an .app, and for Android an .apk, for example "artifact_paths": ["build/*.xcarchive"]`)
	// ErrSeveralApps: the maker has to say which one.
	ErrSeveralApps = errors.New(`the build returned several apps; name the result in "file"`)
	// ErrNotTrusted: an app goes to a phone only from a Mac, or another machine, that we trust.
	ErrNotTrusted = errors.New("this build did not run on a machine that is trusted, so its app gets no link for a phone; " +
		"a build with an uploaded source, or with secrets, runs on trusted machines only")
	// ErrTrustUnknown: whether we trust the machine cannot be found out now.
	ErrTrustUnknown = errors.New("it cannot be checked at the moment whether the machine of this build is trusted; try again shortly")
	// ErrTooManyLinks: the maker has made very many today.
	ErrTooManyLinks = errors.New("too many links were made in the last 24 hours")
	// ErrTooMuchStored: the maker has no room left.
	ErrTooMuchStored = errors.New("too much is kept already for the phones of your apps; withdraw what is not needed any more")
	// ErrStoreFull: there is no more room for those who have used up what every maker has.
	ErrStoreFull = errors.New("our store for apps is full at the moment; try again later")
	// ErrStoreAway: the store did not do what it should.
	ErrStoreAway = errors.New("our store for apps does not answer at the moment; try again shortly")

	// ErrCrowd: the line of those who ask without an account is too long, or the database too slow.
	ErrCrowd = errors.New("too many ask at the moment; try again shortly")

	// ErrNoFile is what a Store returns for a file that is not there, or not ready.
	ErrNoFile = errors.New("install: no such file")
)

// KindOwn is the only kind of link so far: the app of a person for their own iPhone. The
// kind is always the one that is stored with the link, never what a request says.
const KindOwn = "own"

// State of a file.
type State string

const (
	Making   State = "making"
	Stopping State = "stopping" // its maker has taken it back, and whoever is at work on it deletes it
	Ready    State = "ready"
	Refused  State = "refused" // no such file can be made of this result
	Gone     State = "gone"    // it is deleted, or only waits for that, and a new one can be made
)

// File is the file for the phone, made out of one result of a build. It is a copy of its
// own: the results of a build go after some days, this one stays while somebody needs it.
type File struct {
	ID          string
	WorkspaceID string // the maker
	// BuildID, Result and ResultSHA256 say what it was made of, ProviderID and AttemptID on
	// which Mac that was.
	BuildID, Result, ResultSHA256 string
	ProviderID, AttemptID         string
	State                         State
	// Bytes is its size, or the room that is kept for it while it is being made.
	Bytes  int64
	SHA256 string
	Facts  Facts
	// Refusal is why it cannot be made. In the states Stopping and Gone it is why the file is
	// not there: one of the words below, and nil if it was our fault.
	Refusal *archive.Problem
	MadeAt  time.Time
	// KeepUntil is until when it stays although no link needs it. Zero: the usual hour.
	KeepUntil time.Time
}

const (
	noRoom    = "too_much_stored"
	storeFull = "store_full"
	withdrawn = "withdrawn"
	replaced  = "replaced"
)

// Facts is what we know about the app in a file. It is read for every look at a link and for
// every piece of a download, so nothing belongs here that a build can make long.
type Facts struct {
	// Platform is empty for an iPhone.
	Platform string      `json:"platform,omitempty"`
	App      archive.App `json:"app"`
	// Android is there for an app for Android. Its App has the package as BundleID.
	Android *Android `json:"android,omitempty"`
	// Commit is set if the build was ordered for one commit, and not for a branch.
	Commit       string    `json:"commit,omitempty"`
	SourceSHA256 string    `json:"source_sha256,omitempty"`
	StartedAt    time.Time `json:"started_at"`
	BuiltAt      time.Time `json:"built_at"`
	// MacTrustedAt is since when we trusted the Mac when it built this.
	MacTrustedAt time.Time `json:"mac_trusted_at"`
}

func prefix(id string) string { return "installs/" + id + "/" }

func (f *File) key() string {
	if f.isAndroid() {
		return prefix(f.ID) + "app.apk"
	}
	return prefix(f.ID) + "app.ipa"
}

// Secret is a reference, a key or a mark: 32 random bytes as 43 characters. It is a type of
// its own so that no log, error or trace can show it by accident.
type Secret struct{ text string }

// NewSecret returns a fresh one.
func NewSecret() Secret {
	var b [32]byte
	_, _ = rand.Read(b[:]) // never fails
	return Secret{base64.RawURLEncoding.EncodeToString(b[:])}
}

// ParseSecret returns false for what NewSecret cannot have made.
func ParseSecret(text string) (Secret, bool) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil || len(b) != 32 || len(text) != 43 {
		return Secret{}, false
	}
	return Secret{text}, true
}

// Reveal returns the characters. Only the answer to the person they belong to has them.
func (s Secret) Reveal() string { return s.text }

func (Secret) String() string               { return "[secret]" }
func (Secret) GoString() string             { return "[secret]" }
func (Secret) MarshalText() ([]byte, error) { return []byte("[secret]"), nil }

// keyFor makes the key of an installation out of a secret that the helper has drawn for this use
// of a link. So the same request again gets the same key, and we have to keep neither of them.
func keyFor(attempt, reference Secret) Secret {
	mac := hmac.New(sha256.New, []byte(attempt.text))
	mac.Write([]byte("installation key of " + reference.text))
	return Secret{base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}
}

// Hash is what we keep of a reference or a key. It needs no salt and no slow function: nobody
// can go through 256 random bits.
func (s Secret) Hash() Hash { return sha256.Sum256([]byte(s.text)) }

// Hash is the SHA-256 of a Secret.
type Hash [sha256.Size]byte

// Link is a link as it is stored.
type Link struct {
	Hash Hash
	// ID is what its maker calls it by. It opens nothing.
	ID         string
	Kind       string
	MakerID    string
	BuildID    string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RedeemedAt *time.Time
	// End is set if it ended before its time and nobody had used it.
	End End
	// File is nil when it is no longer there.
	File *File
}

// End is why a link or an installation has ended before its time.
type End string

const (
	Replaced  End = replaced  // by a newer version, or by a newer link for the same app
	Withdrawn End = withdrawn // by its maker
)

// LinkState is what its maker is told about a link.
type LinkState struct {
	ID string
	// State is "open", "expired", "installed" while the installation from it goes on, "used" if
	// nothing is known about that any more, or an End.
	State                string
	CreatedAt, ExpiresAt time.Time
	UsedAt               *time.Time
}

// Installation is an app on an iPhone, as far as we know it: a key, and what it is for. We
// know neither the iPhone nor the person.
type Installation struct {
	Kind string
	End  End // empty while it goes on
	File *File
	// SeenAt is its last sign of life, up to a day too early: it is written down once a day.
	SeenAt time.Time
}

// KnownUntil is when it is forgotten, with its file, if nobody asks with its key until then.
func (in *Installation) KnownUntil() time.Time { return in.SeenAt.Add(Keep) }

// Usage is what is kept, in bytes. Of the files of one app only the largest one counts for its
// maker: a new version takes the place of the one before it.
type Usage struct {
	Customer int64   // for the iPhones of this maker
	Others   []int64 // the same for each other maker
	All      int64   // all that is there, also twice, and with the files of builds
}

// TakenBack is what a maker has taken back.
type TakenBack struct {
	// Gone are the files that can be deleted at once, and Stopping those that somebody is still
	// at work on.
	Gone, Stopping []string
	// Known: there was a file of that result, taken back now or before.
	Known bool
}

// Store keeps all this. Each call is one transaction.
type Store interface {
	// Begin returns the file for f.BuildID and f.Result if there is one, whatever its state, but
	// not one that was taken back. Else it stores f, and created is true. ErrBusy if the maker
	// has another file that somebody is at work on, also if it was taken back. Such a file that
	// was not touched since silentSince is taken for gone.
	Begin(ctx context.Context, f *File, silentSince time.Time) (stored *File, created bool, err error)
	// KeepRoom keeps bytes for a file that is being made, of the app with this AppKey, if
	// may agrees with what is kept then, this file included. ErrNoFile if it is not being made
	// any more.
	KeepRoom(ctx context.Context, id, app string, bytes int64, may func(Usage) error) error
	// TouchFile says that f is still being made. It returns false if the store does not think
	// so.
	TouchFile(ctx context.Context, id string) (bool, error)
	// Finish stores what became of a file that was being made. It returns false, and changes
	// nothing, if it is not being made any more. When it is ready it takes the place of the
	// others of the same app of the same maker, and of those of the same result: links to those
	// end, and those that no installation needs are gone. Their ids are returned: their objects
	// can be deleted.
	Finish(ctx context.Context, f *File, r Rights) (kept bool, gone []string, err error)
	// Certificate is the one that the newest file of this app of this maker is signed with, also
	// if that file is gone. It is empty if there was none in the last year.
	Certificate(ctx context.Context, makerID, app string) (string, error)
	// AddAddress stores the hash of an address of the file of a link, good until then. It is one
	// of `most` that the link gives, and with the last one the link is used. One of the errors
	// ErrLink… if it cannot be used.
	AddAddress(ctx context.Context, link, address Hash, at, until time.Time, most int) error
	// Address returns the file for an address. ErrLinkUnknown if there is none, and another of the
	// errors ErrLink… if the address or its link has ended.
	Address(ctx context.Context, address Hash, at time.Time) (*File, error)
	// File returns ErrNoFile if there is none.
	File(ctx context.Context, id string) (*File, error)
	// Rights returns those of a file.
	Rights(ctx context.Context, id string) (Rights, error)
	// Largest returns the files that take most of the maker's room.
	Largest(ctx context.Context, makerID string, most int) ([]*File, error)
	// ReadyFiles are those of a build that can be handed out.
	ReadyFiles(ctx context.Context, buildID string) ([]*File, error)
	// AddLink stores l for the file with this id. ErrNoFile if that is not ready,
	// ErrTooManyLinks if the maker has made `most` in the 24 hours before. mark becomes the
	// maker's if they have none yet.
	AddLink(ctx context.Context, l Link, fileID string, mark Secret, most int) error
	// Link returns ErrLinkUnknown if there is none.
	Link(ctx context.Context, h Hash) (*Link, error)
	// Links returns what became of the links for a build of this maker, the newest first.
	Links(ctx context.Context, makerID, buildID string, at time.Time, most int) ([]LinkState, error)
	// WithdrawLink ends a link of this maker or, if it was used, the installation from it. It
	// changes nothing if both have ended already. ErrLinkUnknown if there is no such link for
	// this build.
	WithdrawLink(ctx context.Context, makerID, buildID, id string, at time.Time) error
	// WithdrawFiles ends the files made of a build of this maker, of one result or of all if
	// that is empty, with all links to them and all installations.
	WithdrawFiles(ctx context.Context, makerID, buildID, result string, at time.Time) (TakenBack, error)
	// Redeem uses up a link and stores an installation for it with the hash of its key, both
	// or neither. One of the errors ErrLink… if it cannot be used. An installation of the same
	// kind of the same app of the same maker ends by it. If it was used for this very key, the
	// answer is the same once more, or ErrReplaced or ErrWithdrawn if that installation has ended.
	Redeem(ctx context.Context, link, key Hash, at time.Time) (l *Link, mark Secret, err error)
	// Installation returns ErrKeyUnknown if there is none. It counts as a sign of life.
	Installation(ctx context.Context, key Hash, at time.Time) (*Installation, error)
	// Remove forgets an installation, whether it goes on or not. It is no error if there is none.
	Remove(ctx context.Context, key Hash) error
	// Collect marks the files as gone that nobody needs at that time. It returns the ids of those
	// whose objects have to be deleted, and the makers take turns: one with thousands of files
	// does not keep the others from getting their room back.
	Collect(ctx context.Context, at time.Time, most int) ([]string, error)
	// Cleared says that the object of a file that was given up is deleted. It takes no room then.
	Cleared(ctx context.Context, id string) error
	// Drop forgets the files that were cleared before that time.
	Drop(ctx context.Context, before time.Time) error
	// Forget deletes the links that expired before that time, and the installations without a
	// sign of life since then.
	Forget(ctx context.Context, before time.Time) error
}

// CollectTimes are the times that Collect goes by, seen from at.
func CollectTimes(at time.Time) (silentSince, refusedBefore, madeBefore time.Time) {
	return at.Add(-silent), at.Add(-answerLife), at.Add(-unclaimed)
}

// Builds is what we need of builds.Service.
type Builds interface {
	Get(ctx context.Context, workspaceID, id string) (*builds.Build, error)
	OpenResult(ctx context.Context, workspaceID, id, name string) (*builds.Artifact, io.ReadSeekCloser, error)
}

// Limits bounds what is kept and who waits. A value of 0 is the default.
type Limits struct {
	// CustomerBytes is for the files of one maker, default 1000 MB.
	CustomerBytes int64
	// StoredBytes is for the files of all builds and iPhones together, as in builds.Limits.
	// Every maker has a fiftieth of it for sure. Above that they share three tenths of it: files
	// for iPhones can stay for a year, and those of builds need room again every day.
	StoredBytes int64
	// DailyLinks is how many links one maker can make in 24 hours, default 100.
	DailyLinks int
	// KeepSigned is how long an app stays that its maker has signed and sent back, if no link needs
	// it longer. Default builds.DefaultRetention, as for the results of a build.
	KeepSigned time.Duration
	// Patience is how long after its start a call without an account still gets a turn at the
	// database, default 45 seconds. A request has a minute.
	Patience time.Duration
}

// Options are the parts of a Service. All but Limits, Now and Logger are needed.
type Options struct {
	Store   Store
	Builds  Builds
	Storage s3artifact.Storage
	// Trust says when a Mac was a trusted one.
	Trust  func(ctx context.Context, providerID string) (Trust, error)
	Limits Limits
	Now    func() time.Time
	Logger *slog.Logger
}

// Service is safe for concurrent use, also by several replicas on one Store.
type Service struct {
	Options
	places   *semaphore.Weighted
	arrivals *semaphore.Weighted // of signed apps
	line     *semaphore.Weighted // of the strangers
	stops    sync.Map            // by the id of each file that is being made here, what ends the work
	running  context.Context
	stop     context.CancelFunc
	making   sync.WaitGroup
	said     atomic.Int64 // when the log last heard that the database stands, in seconds
}

// New returns a Service. Call Close at the end of the program.
func New(o Options) *Service {
	o.Limits.CustomerBytes = cmp.Or(o.Limits.CustomerBytes, 1000<<20)
	o.Limits.StoredBytes = cmp.Or(o.Limits.StoredBytes, builds.DefaultLimits.StoredBytes)
	o.Limits.DailyLinks = cmp.Or(o.Limits.DailyLinks, 100)
	o.Limits.KeepSigned = cmp.Or(o.Limits.KeepSigned, builds.DefaultRetention)
	o.Limits.Patience = cmp.Or(o.Limits.Patience, 45*time.Second)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	s := &Service{Options: o, places: semaphore.NewWeighted(parallel), arrivals: semaphore.NewWeighted(arriving),
		line: semaphore.NewWeighted(strangers)}
	s.running, s.stop = context.WithCancel(context.Background())
	return s
}

// Close breaks off the files that are being made and returns when the store knows about it.
// Whoever asks again gets a new try, from any replica.
func (s *Service) Close(ctx context.Context) error {
	s.stop()
	done := make(chan struct{})
	go func() { s.making.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("files for phones are still being made: %w", ctx.Err())
	}
}

// Offer is a new link.
type Offer struct {
	ID        string
	Reference Secret
	Kind      string
	ExpiresAt time.Time
	File      *File
	Rights    Rights
}

// NewLink makes a link for the app of a build. The first time this makes the file as well:
// if that takes longer than wait, the answer is ErrMaking, and the work goes on. result names
// one of the results of the build, or is empty if there is only one that it can be.
// An *archive.Problem says why this app cannot be installed.
func (s *Service) NewLink(ctx context.Context, workspaceID, buildID, result string, wait time.Duration) (*Offer, error) {
	b, err := s.Builds.Get(ctx, workspaceID, buildID)
	if err != nil {
		return nil, err
	}
	f, err := s.fileOf(ctx, b, result, wait)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	o := &Offer{ID: newID(), Reference: NewSecret(), Kind: KindOwn, ExpiresAt: now.Add(LinkLife), File: f}
	l := Link{Hash: o.Reference.Hash(), ID: o.ID, Kind: o.Kind, MakerID: workspaceID, BuildID: b.ID, CreatedAt: now, ExpiresAt: o.ExpiresAt}
	if o.Rights, err = s.Store.Rights(ctx, f.ID); err == nil {
		err = s.Store.AddLink(ctx, l, f.ID, NewSecret(), s.Limits.DailyLinks)
	}
	if errors.Is(err, ErrNoFile) {
		// It was there a moment ago.
		if f, err = s.Store.File(ctx, f.ID); err == nil && f.Refusal != nil {
			return nil, f.whyGone()
		}
		if err == nil || errors.Is(err, ErrNoFile) {
			err = ErrMaking // nobody needed it and it was deleted; the next call makes it again
		}
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// patient returns the context for all questions of one call without an account.
func (s *Service) patient(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.Limits.Patience)
}

// asStranger asks the database something for a caller without an account, whose context is from
// patient. Of these questions a few run at a time, and the others wait in line. So a flood of links
// that nobody knows makes the real ones slower and does not refuse them, and the customers hardly
// notice it. A limit by number could not do that: nothing tells a stranger from a guest before the
// answer is there.
//
// A question goes on when its caller has gone. Else it would end with its connection to the
// database, and strangers who hang up would have us open new ones all the time.
func (s *Service) asStranger(ctx context.Context, ask func(context.Context) error) error {
	err := func() error {
		if err := s.line.Acquire(ctx, 1); err != nil {
			return err
		}
		defer s.line.Release(1)
		question, stop := context.WithTimeout(context.WithoutCancel(ctx), longest)
		defer stop()
		err := ask(question)
		if errors.Is(err, context.DeadlineExceeded) {
			s.databaseStands()
		}
		return err
	}()
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return ctx.Err() // nobody hears the answer
	case errors.Is(err, context.DeadlineExceeded):
		return ErrCrowd
	}
	return err
}

// databaseStands tells the log why callers hear that too many ask, once a minute.
func (s *Service) databaseStands() {
	now, last := time.Now().Unix(), s.said.Load()
	if now-last >= 60 && s.said.CompareAndSwap(last, now) {
		s.Logger.Warn("the database does not answer in time; callers without an account hear 503 busy", slog.String("waited", longest.String()))
	}
}

// Trust is when a Mac was a trusted one. Since is the begin of the time that goes on now, without a break; zero: it is
// none now. Before are the times that ended because the Mac was set up again: the program that built something in one
// of them was trusted from the begin to the end of it, and what comes after it changes nothing of that. A mark that an
// administrator took away is in neither.
type Trust struct {
	Since  time.Time
	Before []Period
}

// Period is one of these times.
type Period struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
}

// over returns since when the Mac was trusted while it built something from began to ended, and zero when it was not.
func (t Trust) over(began, ended time.Time) time.Time {
	if !t.Since.IsZero() && !t.Since.After(began) {
		return t.Since
	}
	for _, p := range t.Before {
		if !p.From.IsZero() && !p.From.After(began) && !ended.Before(began) && !ended.After(p.Until) {
			return p.From
		}
	}
	return time.Time{}
}

// trusted returns since when we trusted the Mac of a build that ran from began to ended. A mark that
// came later does not count for it, nor one that was taken away in between: nobody knows then
// what the Mac was when it built this.
func (s *Service) trusted(ctx context.Context, providerID string, began, ended time.Time) (time.Time, error) {
	if providerID == "" || began.IsZero() {
		return time.Time{}, ErrNotTrusted
	}
	trust, err := s.Trust(ctx, providerID)
	if err != nil {
		if ctx.Err() == nil { // else the caller has gone, or has waited too long before
			s.Logger.Error("whether a Mac is trusted is not known", slog.String("provider_id", providerID), slog.String("error", err.Error()))
		}
		return time.Time{}, ErrTrustUnknown
	}
	since := trust.over(began, ended)
	if since.IsZero() {
		return time.Time{}, ErrNotTrusted
	}
	return since, nil
}

// Lookup says what a link is for and changes nothing.
func (s *Service) Lookup(ctx context.Context, reference string) (*Link, error) {
	ref, ok := ParseSecret(reference)
	if !ok {
		return nil, ErrLinkUnknown
	}
	ctx, cancel := s.patient(ctx)
	defer cancel()
	var l *Link
	err := s.asStranger(ctx, func(ctx context.Context) (err error) { l, err = s.Store.Link(ctx, ref.Hash()); return err })
	switch {
	case err != nil:
		return nil, err
	case l.RedeemedAt != nil:
		return nil, ErrLinkUsed
	case l.End != "":
		return nil, l.End.Link()
	case !l.ExpiresAt.After(s.Now()) || l.File == nil || l.File.State != Ready:
		return nil, ErrLinkExpired
	}
	// Asked each time: a Mac may have lost our trust since the link was made.
	if _, err := s.trusted(ctx, l.File.ProviderID, l.File.Facts.StartedAt, l.File.Facts.BuiltAt); errors.Is(err, ErrNotTrusted) {
		s.Logger.Warn("a link is of no use any more, the machine that built its app is not trusted",
			slog.String("build_id", l.File.BuildID), slog.String("provider_id", l.File.ProviderID))
		return nil, ErrLinkExpired
	} else if err != nil {
		return nil, err
	}
	return l, nil
}

// Redeemed is what a link was exchanged for.
type Redeemed struct {
	Kind string
	File *File
	Key  Secret
	// Mark is the maker's, the same for all their apps. Only an own app gets it.
	Mark Secret
}

// Redeem uses the link up. Of several calls at the same moment one gets the key. attempt is a
// Secret of the helper for this use of the link, or nil: the same call with the same attempt gets
// the same answer again, for when the first one got lost on its way.
func (s *Service) Redeem(caller context.Context, reference string, attempt *string) (*Redeemed, error) {
	ref, ok := ParseSecret(reference)
	if !ok {
		return nil, ErrLinkUnknown
	}
	key := NewSecret()
	if attempt != nil {
		a, ok := ParseSecret(*attempt)
		if !ok {
			return nil, ErrAttempt
		}
		key = keyFor(a, ref)
	}
	ctx, cancel := s.patient(caller)
	defer cancel()
	// A used link goes on to the store, which knows for which key it was used.
	if l, err := s.Lookup(ctx, reference); err != nil && !errors.Is(err, ErrLinkUsed) {
		return nil, err
	} else if err == nil && l.File.isAndroid() {
		return nil, ErrOtherPlatform
	}
	var l *Link
	var mark Secret
	err := s.asStranger(ctx, func(ctx context.Context) (err error) {
		// This one does end with its caller, or the link would be used and nobody have the key.
		// Only who has a real link gets here, and not often with the same one.
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		defer context.AfterFunc(caller, stop)()
		l, mark, err = s.Store.Redeem(ctx, ref.Hash(), key.Hash(), s.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	r := &Redeemed{Kind: l.Kind, File: l.File, Key: key}
	if l.Kind == KindOwn {
		r.Mark = mark
	}
	return r, nil
}

// installed returns the installation that has this key, if it goes on. Its file is ready then. ctx
// is from patient.
func (s *Service) installed(ctx context.Context, key string) (*Installation, error) {
	k, ok := ParseSecret(key)
	if !ok {
		return nil, ErrKeyUnknown
	}
	// The store reads the installation and then its file. If both end in between, only a second
	// look says why.
	for range 2 {
		var in *Installation
		err := s.asStranger(ctx, func(ctx context.Context) (err error) {
			in, err = s.Store.Installation(ctx, k.Hash(), s.Now())
			return err
		})
		switch {
		case err != nil:
			return nil, err
		case in.End == Withdrawn:
			return nil, ErrWithdrawn
		case in.End != "":
			return nil, ErrReplaced
		case in.File != nil && in.File.State == Ready:
			return in, nil
		}
	}
	return nil, ErrOtherFile
}

// Current returns the installation with this key: what the iPhone has, and until when we know of
// it. The helper asks with every renewal.
func (s *Service) Current(ctx context.Context, key string) (*Installation, error) {
	ctx, cancel := s.patient(ctx)
	defer cancel()
	return s.installed(ctx, key)
}

// Report takes from the helper that the file with the SHA-256 sum is on the iPhone, for the first
// time or signed anew. The helper repeats it until it has an answer. An app of a person's own has
// one file for ever, so there is nothing to write down but the sign of life.
func (s *Service) Report(ctx context.Context, key, event, sum string) error {
	in, err := s.Current(ctx, key)
	switch {
	case err != nil:
		return err
	case event != "installed" && event != "renewed":
		return ErrEvent
	case sum != in.File.SHA256:
		return ErrOtherFile
	}
	return nil
}

// Remove forgets the installation with this key: the app is not on the iPhone any more. A second
// call finds nothing and is no error, nor is a key that we have never had: the helper repeats it
// until it has an answer. The link stays used, and the next Sweep deletes the file if nobody else
// needs it.
func (s *Service) Remove(ctx context.Context, key string) error {
	k, ok := ParseSecret(key)
	if !ok {
		return ErrKeyUnknown
	}
	ctx, cancel := s.patient(ctx)
	defer cancel()
	return s.asStranger(ctx, func(ctx context.Context) error { return s.Store.Remove(ctx, k.Hash()) })
}

// Rights returns what the app of the installation with this key was built for.
func (s *Service) Rights(ctx context.Context, key string) (Rights, error) {
	ctx, cancel := s.patient(ctx)
	defer cancel()
	in, err := s.installed(ctx, key)
	if err != nil {
		return Rights{}, err
	}
	var r Rights
	err = s.asStranger(ctx, func(ctx context.Context) (err error) { r, err = s.Store.Rights(ctx, in.File.ID); return err })
	if errors.Is(err, ErrNoFile) {
		if _, err = s.installed(ctx, key); err == nil { // it has ended just now, and this says why
			err = ErrOtherFile
		}
	}
	return r, err
}

// Open returns the file of the installation that has this key. sum is the SHA-256 that the
// caller expects, or empty.
func (s *Service) Open(ctx context.Context, key, sum string) (*File, io.ReadSeekCloser, error) {
	patient, cancel := s.patient(ctx) // the file itself may take longer
	defer cancel()
	in, err := s.installed(patient, key)
	if err != nil {
		return nil, nil, err
	}
	if sum != "" && sum != in.File.SHA256 {
		return nil, nil, ErrOtherFile
	}
	f, _, err := s.Storage.Open(ctx, in.File.key())
	if err != nil {
		if _, ended := s.installed(patient, key); errors.Is(ended, ErrWithdrawn) || errors.Is(ended, ErrReplaced) || errors.Is(ended, ErrKeyUnknown) {
			return nil, nil, ended // just now, and its file was deleted at once
		}
		if ctx.Err() == nil {
			s.Logger.Error("the file of an installation cannot be read", slog.String("file_id", in.File.ID), slog.String("error", err.Error()))
		}
		return nil, nil, ErrStoreAway
	}
	return in.File, f, nil
}

// Link is what whoever opens a link with this end hears.
func (e End) Link() error {
	if e == Withdrawn {
		return ErrLinkWithdrawn
	}
	return ErrLinkReplaced
}

// Links returns what became of the links for a build, the newest first.
func (s *Service) Links(ctx context.Context, workspaceID, buildID string) ([]LinkState, error) {
	if _, err := s.Builds.Get(ctx, workspaceID, buildID); err != nil {
		return nil, err
	}
	return s.Store.Links(ctx, workspaceID, buildID, s.Now(), mostLinks)
}

// WithdrawLink takes a link back or, if it was used, ends the installation from it. Nothing
// happens on the phone: on an iPhone the helper hears it when it asks for the app the next time.
// Addresses from the link end at once.
func (s *Service) WithdrawLink(ctx context.Context, workspaceID, buildID, id string) error {
	return s.Store.WithdrawLink(ctx, workspaceID, buildID, id, s.Now())
}

// Withdraw takes back all links for a build, ends all installations from it and deletes the
// file, for one result of the build or for all if that is empty. A new link makes the file anew,
// as long as the build has its results. ErrNoResult if the build has none of that name.
func (s *Service) Withdraw(ctx context.Context, workspaceID, buildID, result string) error {
	b, err := s.Builds.Get(ctx, workspaceID, buildID)
	if err != nil {
		return err
	}
	back, err := s.Store.WithdrawFiles(ctx, workspaceID, buildID, result, s.Now())
	if err != nil {
		return err
	}
	if result != "" && !back.Known && !slices.ContainsFunc(b.Artifacts, func(a builds.Artifact) bool { return a.Name == result }) {
		// Whoever is in a hurry would else believe that it is done.
		return fmt.Errorf("%w: the build has no result with the name %q, and no app made of one is kept here", ErrNoResult, result)
	}
	for _, id := range back.Stopping {
		// If another replica is at work on it, that one finds out by itself.
		if stop, here := s.stops.Load(id); here {
			stop.(context.CancelFunc)()
		}
	}
	s.clear(ctx, back.Gone)
	return nil
}

// clear deletes files that are gone, so that their maker has the room at once. What it does not
// manage is left to Sweep.
func (s *Service) clear(ctx context.Context, ids []string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, id := range ids {
		if err := s.delete(ctx, id); err != nil {
			s.Logger.Warn("a file that nobody needs is still there", slog.String("file_id", id), slog.String("error", err.Error()))
			return
		}
	}
}

func (s *Service) delete(ctx context.Context, id string) error {
	if err := s.Storage.DeletePrefix(ctx, prefix(id)); err != nil {
		return fmt.Errorf("delete the file %s: %w", id, err)
	}
	return s.Store.Cleared(ctx, id)
}

// Sweep deletes the files that nobody needs any more, and what is older than Keep.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.Now()
	ids, err := s.Store.Collect(ctx, now, 100)
	if err != nil {
		return err
	}
	var failed []error
	for _, id := range ids {
		if err := s.delete(ctx, id); err != nil {
			failed = append(failed, err)
		}
		if len(failed) == 10 || ctx.Err() != nil {
			break // the store itself is away
		}
	}
	return errors.Join(append(failed, s.Store.Drop(ctx, now.Add(-answered)), s.Store.Forget(ctx, now.Add(-Keep)))...)
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
