// Package install hands a finished app to the iPhone of the person who made it (ADR 0005).
//
// It makes the one file for the iPhone out of a result of a build, a link to it that works
// once and for a day, and, for that link, a key with which the iPhone fetches the file. The
// link and the key are the whole right: whoever has them needs no account. So they stand in
// no address, no log and no trace, and here only their hashes are kept.
package install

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
	"sync"
	"time"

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
	// slack is what the new archive can have more than the old one: "Payload/" in front of
	// each name, twice for each of the 100,000 files there may be.
	slack = 2 << 20
)

var touchEvery = 30 * time.Second // a test shortens it

var (
	// ErrLinkUnknown: there is no such link, or it is not whole.
	ErrLinkUnknown = errors.New("this link is not known; a part of it may have got lost on the way")
	ErrLinkUsed    = errors.New("this link was used already; it works once")
	ErrLinkExpired = errors.New("this link can no longer be used")
	// ErrKeyUnknown: the request has no key of an installation.
	ErrKeyUnknown = errors.New("the key of the installation is missing or not known")
	// ErrReplaced: the app was installed again with a newer link.
	ErrReplaced = errors.New("this app was installed again with a newer link; only that one goes on")
	// ErrOtherFile: the installation has no file with the SHA-256 that was asked for.
	ErrOtherFile = errors.New("this installation has no such file")

	// ErrMaking: the file is not ready yet.
	ErrMaking = errors.New("the file for the iPhone is being made; ask again in a few seconds")
	// ErrBusy: all places for making files are taken, or the customer has one.
	ErrBusy = errors.New("other files are being made at the moment; try again shortly")
	// ErrNotFinished: only a build that succeeded has an app.
	ErrNotFinished = errors.New("only a build that has succeeded can be installed")
	// ErrNoApp: nothing that the build returned has an app in it.
	ErrNoApp = errors.New(`the build returned no app: its results need an .xcarchive, an .ipa or an .app, for example "artifact_paths": ["build/*.xcarchive"]`)
	// ErrSeveralApps: the maker has to say which one.
	ErrSeveralApps = errors.New(`the build returned several apps; name the result in "file"`)
	// ErrNotTrusted: an app goes to an iPhone only from a Mac that we trust.
	ErrNotTrusted = errors.New("this build did not run on a Mac that is trusted, so its app gets no link for an iPhone; " +
		"a build with an uploaded source, or with secrets, runs on trusted Macs only")
	// ErrTrustUnknown: whether we trust the Mac cannot be found out now.
	ErrTrustUnknown = errors.New("it cannot be checked at the moment whether the Mac of this build is trusted; try again shortly")
	// ErrTooManyLinks: the maker has made very many today.
	ErrTooManyLinks = errors.New("too many links were made in the last 24 hours")
	// ErrTooMuchStored: the maker has no room left.
	ErrTooMuchStored = errors.New("too much is kept already for the iPhones of your apps; a file goes when its app is installed anew, or when nobody uses its link")
	// ErrStoreFull: nobody has.
	ErrStoreFull = errors.New("our store for apps is full at the moment; try again later")
	// ErrStoreAway: the store did not do what it should.
	ErrStoreAway = errors.New("our store for apps does not answer at the moment; try again shortly")

	// ErrNoFile is what a Store returns for a file that is not there, or not ready.
	ErrNoFile = errors.New("install: no such file")
)

// KindOwn is the only kind of link so far: the app of a person for their own iPhone. The
// kind is always the one that is stored with the link, never what a request says.
const KindOwn = "own"

// State of a file.
type State string

const (
	Making  State = "making"
	Ready   State = "ready"
	Refused State = "refused" // no such file can be made
	Gone    State = "gone"    // it only waits for its object to be deleted
)

// File is the file for the iPhone, made out of one result of a build. It is a copy of its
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
	// Refusal is why it cannot be made.
	Refusal *archive.Problem
	MadeAt  time.Time
}

// Facts is what we know about the app in a file.
type Facts struct {
	App archive.App `json:"app"`
	// Rights are the names of those that the app was built for. RightsKnown is false if the
	// build did not return its .entitlements: an app without a signature does not say them.
	Rights      []Right `json:"rights,omitempty"`
	RightsKnown bool    `json:"rights_known"`
	// Commit is set if the build was ordered for one commit, and not for a branch.
	Commit       string    `json:"commit,omitempty"`
	SourceSHA256 string    `json:"source_sha256,omitempty"`
	StartedAt    time.Time `json:"started_at"`
	BuiltAt      time.Time `json:"built_at"`
	// MacTrustedAt is since when we trust the Mac.
	MacTrustedAt time.Time `json:"mac_trusted_at"`
}

func prefix(id string) string { return "installs/" + id + "/" }

func (f *File) key() string { return prefix(f.ID) + "app.ipa" }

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

// Hash is what we keep of a reference or a key. It needs no salt and no slow function: nobody
// can go through 256 random bits.
func (s Secret) Hash() Hash { return sha256.Sum256([]byte(s.text)) }

// Hash is the SHA-256 of a Secret.
type Hash [sha256.Size]byte

// Link is a link as it is stored.
type Link struct {
	Hash       Hash
	Kind       string
	MakerID    string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RedeemedAt *time.Time
	// File is nil when it is no longer there.
	File *File
}

// Installation is an app on an iPhone, as far as we know it: a key, and what it is for. We
// know neither the iPhone nor the person.
type Installation struct {
	Kind    string
	EndedAt *time.Time
	File    *File
}

// Usage is what is kept, in bytes: for the iPhones of one customer, for all iPhones, and
// together with the files of builds.
type Usage struct{ Customer, Installs, All int64 }

// Store keeps all this. Each call is one transaction.
type Store interface {
	// Begin returns the file for f.BuildID and f.Result if there is one, whatever its state.
	// Else it stores f if may agrees with what is kept then, f included, and created is true.
	// ErrBusy if the customer has another file that is being made. A file that is being made
	// and was not touched since silentSince is taken for gone.
	Begin(ctx context.Context, f *File, silentSince time.Time, may func(Usage) error) (stored *File, created bool, err error)
	// TouchFile says that f is still being made. It returns false if the store does not think
	// so.
	TouchFile(ctx context.Context, id string) (bool, error)
	// Finish stores what became of a file that was being made. It returns false, and changes
	// nothing, if it is not being made any more.
	Finish(ctx context.Context, f *File) (bool, error)
	// File returns ErrNoFile if there is none.
	File(ctx context.Context, id string) (*File, error)
	// ReadyFiles are those of a build that can be handed out.
	ReadyFiles(ctx context.Context, buildID string) ([]*File, error)
	// AddLink stores l for the file with this id. ErrNoFile if that is not ready,
	// ErrTooManyLinks if the maker has made `most` in the 24 hours before. mark becomes the
	// maker's if they have none yet.
	AddLink(ctx context.Context, l Link, fileID string, mark Secret, most int) error
	// Link returns ErrLinkUnknown if there is none.
	Link(ctx context.Context, h Hash) (*Link, error)
	// Redeem uses up a link and stores an installation for it with the hash of its key, both
	// or neither. ErrLinkUnknown, ErrLinkUsed or ErrLinkExpired if it cannot be used. An
	// installation of the same kind of the same app of the same maker ends by it.
	Redeem(ctx context.Context, link, key Hash, at time.Time) (l *Link, mark Secret, err error)
	// Installation returns ErrKeyUnknown if there is none. It counts as a sign of life.
	Installation(ctx context.Context, key Hash, at time.Time) (*Installation, error)
	// Collect marks the files as gone that nobody needs at that time, and returns the ids of
	// all that are gone.
	Collect(ctx context.Context, at time.Time, most int) ([]string, error)
	// Drop forgets a file whose object is deleted.
	Drop(ctx context.Context, id string) error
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

// Limits bounds what is kept. A value of 0 is the default.
type Limits struct {
	// CustomerBytes is for the files of one maker, default 1000 MB.
	CustomerBytes int64
	// StoredBytes is for the files of all builds and iPhones together, as in builds.Limits.
	// Files for iPhones may take half of it: they can stay for a year, and the others only
	// for days.
	StoredBytes int64
	// DailyLinks is how many links one maker can make in 24 hours, default 100.
	DailyLinks int
}

// Options are the parts of a Service. All but Limits, Now and Logger are needed.
type Options struct {
	Store   Store
	Builds  Builds
	Storage s3artifact.Storage
	// TrustedSince says since when a Mac has been a trusted one without a break. The zero
	// time means that it is none.
	TrustedSince func(ctx context.Context, providerID string) (time.Time, error)
	Limits       Limits
	Now          func() time.Time
	Logger       *slog.Logger
}

// Service is safe for concurrent use, also by several replicas on one Store.
type Service struct {
	Options
	places  chan struct{}
	running context.Context
	stop    context.CancelFunc
	making  sync.WaitGroup
}

// New returns a Service. Call Close at the end of the program.
func New(o Options) *Service {
	o.Limits.CustomerBytes = cmp.Or(o.Limits.CustomerBytes, 1000<<20)
	o.Limits.StoredBytes = cmp.Or(o.Limits.StoredBytes, builds.DefaultLimits.StoredBytes)
	o.Limits.DailyLinks = cmp.Or(o.Limits.DailyLinks, 100)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	s := &Service{Options: o, places: make(chan struct{}, parallel)}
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
		return fmt.Errorf("files for iPhones are still being made: %w", ctx.Err())
	}
}

// Offer is a new link.
type Offer struct {
	Reference Secret
	Kind      string
	ExpiresAt time.Time
	File      *File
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
	o := &Offer{Reference: NewSecret(), Kind: KindOwn, ExpiresAt: now.Add(LinkLife), File: f}
	l := Link{Hash: o.Reference.Hash(), Kind: o.Kind, MakerID: workspaceID, CreatedAt: now, ExpiresAt: o.ExpiresAt}
	err = s.Store.AddLink(ctx, l, f.ID, NewSecret(), s.Limits.DailyLinks)
	if errors.Is(err, ErrNoFile) {
		err = ErrMaking // nobody needed it and it was deleted just now; the next call makes it again
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// trusted returns since when we trust the Mac of a build that began at that time. A mark that
// came later does not count for it, nor one that was taken away in between: nobody knows then
// what the Mac was when it built this.
func (s *Service) trusted(ctx context.Context, providerID string, began time.Time) (time.Time, error) {
	if providerID == "" || began.IsZero() {
		return time.Time{}, ErrNotTrusted
	}
	since, err := s.TrustedSince(ctx, providerID)
	switch {
	case err != nil:
		s.Logger.Error("whether a Mac is trusted is not known", slog.String("provider_id", providerID), slog.String("error", err.Error()))
		return time.Time{}, ErrTrustUnknown
	case since.IsZero(), since.After(began):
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
	l, err := s.Store.Link(ctx, ref.Hash())
	switch {
	case err != nil:
		return nil, err
	case l.RedeemedAt != nil:
		return nil, ErrLinkUsed
	case !l.ExpiresAt.After(s.Now()) || l.File == nil || l.File.State != Ready:
		return nil, ErrLinkExpired
	}
	// Asked each time: a Mac may have lost our trust since the link was made.
	if _, err := s.trusted(ctx, l.File.ProviderID, l.File.Facts.StartedAt); errors.Is(err, ErrNotTrusted) {
		s.Logger.Warn("a link is of no use any more, the Mac that built its app is not trusted",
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

// Redeem uses the link up. Of several calls at the same moment one gets the key.
func (s *Service) Redeem(ctx context.Context, reference string) (*Redeemed, error) {
	if _, err := s.Lookup(ctx, reference); err != nil {
		return nil, err
	}
	ref, _ := ParseSecret(reference)
	key := NewSecret()
	l, mark, err := s.Store.Redeem(ctx, ref.Hash(), key.Hash(), s.Now())
	if err != nil {
		return nil, err
	}
	r := &Redeemed{Kind: l.Kind, File: l.File, Key: key}
	if l.Kind == KindOwn {
		r.Mark = mark
	}
	return r, nil
}

// Open returns the file of the installation that has this key. sum is the SHA-256 that the
// caller expects, or empty.
func (s *Service) Open(ctx context.Context, key, sum string) (*File, io.ReadSeekCloser, error) {
	k, ok := ParseSecret(key)
	if !ok {
		return nil, nil, ErrKeyUnknown
	}
	in, err := s.Store.Installation(ctx, k.Hash(), s.Now())
	switch {
	case err != nil:
		return nil, nil, err
	case in.EndedAt != nil:
		return nil, nil, ErrReplaced
	case in.File == nil || in.File.State != Ready || sum != "" && sum != in.File.SHA256:
		return nil, nil, ErrOtherFile
	}
	f, _, err := s.Storage.Open(ctx, in.File.key())
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.Error("the file of an installation cannot be read", slog.String("file_id", in.File.ID), slog.String("error", err.Error()))
		}
		return nil, nil, ErrStoreAway
	}
	return in.File, f, nil
}

// Sweep deletes the files that nobody needs any more, and what is older than Keep.
func (s *Service) Sweep(ctx context.Context) error {
	ids, err := s.Store.Collect(ctx, s.Now(), 100)
	if err != nil {
		return err
	}
	var failed []error
	for _, id := range ids {
		err := s.Storage.DeletePrefix(ctx, prefix(id))
		if err == nil {
			err = s.Store.Drop(ctx, id)
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("delete the file %s: %w", id, err))
		}
		if len(failed) == 10 || ctx.Err() != nil {
			break // the store itself is away
		}
	}
	return errors.Join(append(failed, s.Store.Forget(ctx, s.Now().Add(-Keep)))...)
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
