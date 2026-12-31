package builds

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
)

// The files of a build: the source that the customer sends and the Mac fetches,
// and the results the other way round (ADR 0003). They pass through as streams.

var (
	// ErrNoObjectStore: the service has no store, so it can take no files.
	ErrNoObjectStore = errors.New("this installation has no object store configured, so it can neither take a source nor return results")
	// ErrNoSecretsKey: secrets could not be encrypted.
	ErrNoSecretsKey = errors.New("this installation has no key to encrypt secrets with, so it refuses them")
	// ErrBusy: all places for transfers, or for readers of a log, are taken.
	ErrBusy = errors.New("too many transfers are under way at the moment, try again shortly")
	// ErrChecksum: what arrived is not what was sent.
	ErrChecksum = errors.New("the file does not match its checksum in X-Iogrid-Sha256")
	// ErrBrokenOff: the sender went away, or stood still.
	ErrBrokenOff = errors.New("the transfer broke off")
	// ErrNoSuchFile: the build has no file of that name.
	ErrNoSuchFile = errors.New("no such file")
	// ErrOtherSource: the build has its source, and it is another one.
	ErrOtherSource = errors.New("the build has another source already")
)

const (
	// DefaultRetention is how long results and logs are kept.
	DefaultRetention = 3 * 24 * time.Hour
	// MaxResults is how many files the program on a Mac returns, and how many patterns
	// name them.
	MaxResults = 50

	// sourceWait is how long a build waits for its source.
	sourceWait = time.Hour
	// transferLimit bounds one upload. It is shorter than sourceWait, so that a
	// build does not expire while its source comes in.
	transferLimit = 55 * time.Minute
	// parallelUploads is how many sources, and how many results, one replica takes at
	// a time. It bounds the memory: each upload holds a part of 8 MiB. A slow sender keeps
	// a place for most of an hour, so the builds of one customer get only uploadsPerOwner.
	parallelUploads = 6
	uploadsPerOwner = 3
	// parallelLogReaders is the same for connections that follow a log. Each holds a page
	// of it.
	parallelLogReaders = 100
	// parallelChecks is the same for the archives that are looked through. The names of
	// the files in one can take 100 MB.
	parallelChecks = 1
	// minSpeed is how many bytes a second the sender of a file must manage on the
	// average, once we have waited slowGrace for it.
	minSpeed  = 50 << 10
	slowGrace = time.Minute
	// silent is when a file that no build names, and whose entry in the count nobody has
	// touched, is what a stopped pod has left. A pod touches its own every touchEvery.
	silent = 5 * time.Minute
)

var touchEvery = 30 * time.Second // a test shortens it

// slots counts what is under way, so that nobody takes all the places.
type slots struct {
	most, each int // in all, and for one owner
	mu         sync.Mutex
	taken      map[string]int // by owner
	all        int
}

// take returns false if there is no place for owner; own says that they have all of theirs.
// After a true comes a release.
func (s *slots) take(owner string) (ok, own bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if own = s.taken[owner] >= s.each; own || s.all >= s.most {
		return false, own
	}
	if s.taken == nil {
		s.taken = map[string]int{}
	}
	s.all++
	s.taken[owner]++
	return true, false
}

func (s *slots) release(owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all--
	if s.taken[owner]--; s.taken[owner] == 0 {
		delete(s.taken, owner)
	}
}

func objectPrefix(buildID string) string { return "builds/" + buildID + "/" }

// checkedReader passes a file on while it checks size, speed and checksum. It ends with
// io.EOF only if all are right: any other error makes the store drop the upload.
type checkedReader struct {
	r     io.Reader
	now   func() time.Time
	hash  hash.Hash
	want  []byte
	size  int64 // if there is no want
	limit int64
	n     int64
	// waited is how long the sender let us wait. The time that the store takes is not
	// in it.
	waited time.Duration
	// end is what every Read returns from the first error on. The S3 client reads
	// on after some errors.
	end error
}

func (c *checkedReader) Read(p []byte) (int, error) {
	if c.end != nil {
		return 0, c.end
	}
	before := c.now()
	n, err := c.r.Read(p)
	c.waited += c.now().Sub(before)
	c.n += int64(n)
	c.hash.Write(p[:n])
	switch {
	case c.n > c.limit:
		c.end = ErrTooLarge
	case errors.Is(err, io.EOF) && c.want == nil && c.n != c.size:
		c.end = ErrBrokenOff
	case errors.Is(err, io.EOF) && c.want != nil && !bytes.Equal(c.hash.Sum(nil), c.want):
		c.end = ErrChecksum
	case errors.Is(err, io.EOF):
		c.end = io.EOF
		return n, io.EOF
	case err != nil:
		// Not err itself: a sender that goes away is an io.ErrUnexpectedEOF, which
		// the S3 client takes for the regular end of a stream. And its text names an
		// address of ours, which the sender would read.
		c.end = ErrBrokenOff
	case c.waited > slowGrace && float64(c.n) < c.waited.Seconds()*minSpeed:
		c.end = fmt.Errorf("%w: slower than %d KB a second", ErrBrokenOff, minSpeed>>10)
	default:
		return n, nil
	}
	return 0, c.end
}

// incoming is a file on its way into the store.
type incoming struct {
	key, contentType     string
	place                string // see StoredFile
	buildID, workspaceID string
	// sum is its SHA-256 in hex, and size what the sender says, below 0 for nothing.
	sum  string
	size int64
	// sumOf takes the sum of a file whose sender says none: a browser would have to hold all of the file for that.
	// Then size is what counts: less than that has broken off.
	sumOf *string
	// limit is the most that such a file may have; what is its name in a refusal.
	limit int64
	what  string
	body  io.Reader
	// check looks at the stored file, which is deleted if it is refused. It may be nil.
	check func(ctx context.Context, key string) error
}

// upload stores f if it is what it says and there is room for it. It returns the size.
// places is s.sources or s.results: customers who send slowly must not keep the results
// of others waiting, nor the sources.
func (s *Service) upload(ctx context.Context, places *slots, f incoming) (int64, error) {
	want, err := hex.DecodeString(f.sum)
	if f.sumOf != nil {
		want = nil
	} else if err != nil || len(want) != sha256.Size {
		return 0, &ErrValidation{Field: "X-Iogrid-Sha256", Message: "must be the SHA-256 of the file in 64 hexadecimal digits"}
	}
	tooLarge := fmt.Errorf("%w: %s may have %s", ErrTooLarge, f.what, megabytes(f.limit))
	if f.size > f.limit {
		return 0, tooLarge
	}
	if ok, _ := places.take(f.workspaceID); !ok {
		return 0, ErrBusy
	}
	defer places.release(f.workspaceID)
	// If the sender goes away, the request's context ends, but the store has to be
	// told to drop what it has got.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), transferLimit)
	defer cancel()
	counted := StoredFile{Key: f.key, Place: f.place, BuildID: f.buildID, WorkspaceID: f.workspaceID, Bytes: f.size}
	if f.size < 0 {
		counted.Bytes = f.limit
	}
	if err := s.reserve(ctx, counted); err != nil {
		return 0, err
	}
	r := &checkedReader{r: f.body, now: s.now, hash: sha256.New(), want: want, limit: f.limit}
	if f.sumOf != nil {
		r.size = f.size
	}
	err = s.storage.Put(ctx, f.key, f.contentType, r)
	switch {
	case errors.Is(r.end, ErrTooLarge):
		err = tooLarge
	case r.end != nil && !errors.Is(r.end, io.EOF):
		err = r.end
	case errors.Is(err, s3artifact.ErrFull):
		s.logger.Error("the object store takes nothing more, although there should be room; is its quota, or its disk, smaller than BUILD_GATEWAY_MAX_STORED_MB?",
			slog.String("error", err.Error()))
		err = ErrStoreFull
	case err != nil && ctx.Err() != nil && r.waited > transferLimit/2:
		err = fmt.Errorf("%w: it took longer than %s", ErrBrokenOff, transferLimit)
	case err != nil:
		err = s.away(f.key, err)
	case r.end == nil:
		err = s.away(f.key, errors.New("it took only a part of the file"))
	}
	if err != nil {
		s.release(ctx, f.key) // the store has kept nothing of it
		return 0, err
	}
	if f.check != nil {
		if err := f.check(ctx, f.key); err != nil {
			s.remove(ctx, f.key)
			return 0, err
		}
	}
	if counted.Bytes != r.n {
		counted.Bytes = r.n
		if err := s.reserve(ctx, counted); err != nil {
			s.logger.Warn("a file is counted too large", slog.String("key", f.key), slog.String("error", err.Error()))
		}
	}
	if f.sumOf != nil {
		*f.sumOf = hex.EncodeToString(r.hash.Sum(nil))
	}
	return r.n, nil
}

// begin says that the file with this key is on its way, until end is called. Its entry in
// the count is touched meanwhile, so that no pod takes it for what a stopped one has left.
func (s *Service) begin(key string) (end func()) {
	ctx, cancel := context.WithCancel(context.Background())
	s.onTheirWay.Store(key, nil)
	tick, quiet := time.NewTicker(touchEvery), make(chan struct{})
	go func() {
		defer close(quiet)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := s.store.Touch(ctx, key); err != nil && ctx.Err() == nil {
					s.logger.Warn("a transfer could not be marked as alive", slog.String("key", key), slog.String("error", err.Error()))
				}
			}
		}
	}()
	return func() {
		cancel()
		<-quiet // a last touch would keep what nobody names any more for some minutes longer
		s.onTheirWay.Delete(key)
	}
}

// Wait returns when no file is on its way through this process any more. It is for the end
// of the program: a transfer that was cut off still has to tell the store and the count.
func (s *Service) Wait(ctx context.Context) error {
	for {
		left := 0
		s.onTheirWay.Range(func(any, any) bool { left++; return true })
		if left == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%d transfers have not ended: %w", left, ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// reserve counts f before its first byte comes, or again with its real size.
func (s *Service) reserve(ctx context.Context, f StoredFile) error {
	return s.store.Reserve(ctx, f, func(with Usage) error {
		room := s.room
		if f.fromDevice() {
			room = s.roomForApp
		}
		if err := room(with); err != nil {
			return err
		}
		s.nearlyFull(with)
		return nil
	})
}

// release takes files that are not in the store out of the count.
func (s *Service) release(ctx context.Context, prefix string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.store.Release(ctx, prefix); err != nil {
		s.logger.Warn("a file is still counted", slog.String("key", prefix), slog.String("error", err.Error())) // see Sweep
	}
}

// away writes down why the store did not do what it should, and returns what others may
// read about that.
func (s *Service) away(key string, why error) error {
	s.logger.Error("the object store does not work", slog.String("key", key), slog.String("error", why.Error()))
	return ErrStoreAway
}

// checkArchive is for a result that isArchive. It returns an *archive.Problem
// if nobody should unpack it.
func (s *Service) checkArchive(ctx context.Context, key string) error {
	select {
	case s.checks <- struct{}{}:
		defer func() { <-s.checks }()
	case <-ctx.Done():
		return ErrBusy
	}
	f, size, err := s.storage.Open(ctx, key)
	if err != nil {
		return s.away(key, err)
	}
	defer f.Close()
	if isAndroidPackage(key) {
		err = archive.CheckAndroid(f, size)
	} else {
		err = archive.Check(f, size, isIPA(key))
	}
	var problem *archive.Problem
	if err != nil && !errors.As(err, &problem) {
		return s.away(key, err)
	}
	return err
}

func isIPA(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".ipa") }

func isAndroidPackage(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ".apk") || strings.HasSuffix(name, ".aab")
}

func isArchive(name string) bool {
	return isIPA(name) || isAndroidPackage(name) || strings.HasSuffix(strings.ToLower(name), ".zip")
}

// remove deletes an object that turned out not to be needed.
func (s *Service) remove(ctx context.Context, key string) {
	if err := s.drop(ctx, key); err != nil {
		s.logger.Warn("object not deleted yet", slog.String("error", err.Error())) // see Sweep
	}
}

func (s *Service) drop(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := s.storage.DeletePrefix(ctx, key); err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	s.release(ctx, key)
	return nil
}

// PutSource takes the source of a build that waits for it, and queues the build. size is
// below 0 if the customer does not say it.
func (s *Service) PutSource(ctx context.Context, workspaceID, id, sum string, size int64, body io.Reader) (*Build, error) {
	return s.putSource(ctx, &s.sources, false, workspaceID, id, sum, size, body)
}

// PutDemoSource is PutSource for the order of a demo. Its source comes from us, and from
// nobody else: whoever sends one slowly would keep the place of the next demo.
func (s *Service) PutDemoSource(ctx context.Context, workspaceID, id, sum string, size int64, body io.Reader) (*Build, error) {
	return s.putSource(ctx, &s.demoSources, true, workspaceID, id, sum, size, body)
}

func (s *Service) putSource(ctx context.Context, places *slots, demo bool, workspaceID, id, sum string, size int64, body io.Reader) (*Build, error) {
	b, err := s.store.Get(ctx, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if demo != (b.DemoID != "") {
		return nil, fmt.Errorf("%w: the source of a demo comes from us", ErrOtherSource)
	}
	if s.storage == nil {
		return nil, ErrNoObjectStore
	}
	limit := s.limits.Source
	if demo {
		limit = s.limits.PhoneSource
	}
	key := objectPrefix(id) + "source/" + randomHexID() + ".tar.gz"
	var done bool
	var refused error
	b, err = s.store.Update(ctx, id, func(curr *Build) error {
		if done, refused = sourceTaken(curr, sum); done {
			return nil
		}
		// The key goes into the row before the object is there. If this pod is stopped in
		// between, the end of the build still deletes the private code.
		now := s.now()
		curr.SourceKey, curr.SourceSeenAt = key, &now
		return nil
	})
	if err != nil || done {
		return b, errors.Join(err, refused)
	}
	defer s.begin(key)()
	size, err = s.upload(ctx, places, incoming{
		key: key, place: placeSource, contentType: "application/gzip", buildID: id, workspaceID: workspaceID,
		sum: sum, size: size, limit: limit, what: "a source", body: body,
	})
	if err != nil {
		return nil, err
	}
	// The source is here, so the build goes on even if the customer does not wait
	// for the answer.
	ctx = context.WithoutCancel(ctx)
	updated, err := s.store.Update(ctx, id, func(curr *Build) error {
		var err error
		if done, err = sourceTaken(curr, sum); done {
			return err // sent twice at the same time, or ended meanwhile
		}
		now := s.now()
		curr.SourceKey, curr.SourceSHA256, curr.SourceSize, curr.QueuedAt = key, sum, size, &now
		curr.Status = StatusQueued
		return nil
	})
	if err != nil || done {
		s.remove(ctx, key)
		return updated, err
	}
	s.fireWebhook(ctx, updated, "source received")
	return s.dispatch(ctx, updated)
}

// sourceTaken reports whether b does not wait for a source any more. The error is
// nil if it has the one with the checksum sum.
func sourceTaken(b *Build, sum string) (bool, error) {
	switch {
	case b.Source != SourceUpload:
		return true, ErrOtherSource
	case b.SourceSHA256 != "" && b.SourceSHA256 != sum:
		return true, ErrOtherSource
	case b.Status == StatusAwaitingSource:
		return false, nil
	case b.SourceSHA256 == "":
		return true, ErrInvalidTransition // it ended without one
	}
	return true, nil
}

// OpenSource returns the source for the Mac that has the build.
func (s *Service) OpenSource(ctx context.Context, id string) (*Build, io.ReadSeekCloser, error) {
	b, err := s.store.GetByIDInternal(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if b.Status.Terminal() {
		return nil, nil, ErrInvalidTransition
	}
	if b.SourceKey == "" {
		return nil, nil, ErrNoSuchFile
	}
	if s.storage == nil {
		s.storeFailed(ctx, b.ID, placeSource, b.GivenBack, ErrNoObjectStore)
		return nil, nil, ErrNoObjectStore
	}
	failed := func(why error) error {
		if ctx.Err() != nil {
			return why // the Mac went away
		}
		err := s.away(b.SourceKey, why)
		s.storeFailed(ctx, b.ID, placeSource, b.GivenBack, err)
		return err
	}
	f, _, err := s.storage.Open(ctx, b.SourceKey)
	if err != nil {
		return nil, nil, failed(err)
	}
	if b.StoreFailed[placeSource] != "" {
		s.storeFailed(ctx, b.ID, placeSource, b.GivenBack, nil)
	}
	return b, &sourceReader{f, failed}, nil
}

// sourceReader tells when the store fails in the middle of a file.
type sourceReader struct {
	io.ReadSeekCloser
	failed func(why error) error
}

func (r *sourceReader) Read(p []byte) (int, error) {
	n, err := r.ReadSeekCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = r.failed(err)
	}
	return n, err
}

// resultName is a file name that is safe in a path, in a header and on any disk.
var resultName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]{0,127}$`)

// Origin says which attempt at a build a result comes from.
type Origin struct {
	// Round is how many Macs had lost the build or given it back when this one got it.
	Round int
	// ProviderID is the Mac.
	ProviderID, AttemptID string
}

// returned is one of the two lists of files that a build can have.
type returned struct {
	// folder is the first part of StoredFile.Place, and of the key after that of the build.
	folder   string
	field    string // of the order
	patterns func(*Build) []string
	files    func(*Build) *[]Artifact
}

var (
	asResult = returned{"results/", "artifact_paths",
		func(b *Build) []string { return b.ArtifactPaths }, func(b *Build) *[]Artifact { return &b.Artifacts }}
	onFailure = returned{"on-failure/", "artifact_paths_on_failure",
		func(b *Build) []string { return b.ArtifactPathsOnFailure }, func(b *Build) *[]Artifact { return &b.ArtifactsOnFailure }}
)

// PutResult stores a file the build returns. A file of the same name is replaced. size is
// below 0 if the Mac does not say it.
func (s *Service) PutResult(ctx context.Context, id, name, sum string, size int64, from Origin, body io.Reader) (*Artifact, error) {
	return s.put(ctx, asResult, id, name, sum, size, from, body)
}

// PutOnFailure does the same for a file of a build whose command has failed. It goes the
// same way, but nothing about it changes how the build ends or what it costs.
func (s *Service) PutOnFailure(ctx context.Context, id, name, sum string, size int64, from Origin, body io.Reader) (*Artifact, error) {
	a, err := s.put(ctx, onFailure, id, name, sum, size, from, body)
	switch {
	case errors.Is(err, ErrStoreFull):
		err = &reworded{"our store for the files of builds is full at the moment", err}
	case errors.Is(err, ErrStoreAway):
		err = &reworded{"our store for the files of builds does not answer at the moment", err}
	}
	return a, err
}

// reworded is an error with another text: ErrStoreFull and ErrStoreAway promise that a
// build that ends by them costs nothing, and one that has failed before does not.
type reworded struct {
	text string
	error
}

func (e *reworded) Error() string { return e.text }
func (e *reworded) Unwrap() error { return e.error }

func (s *Service) put(ctx context.Context, to returned, id, name, sum string, size int64, from Origin, body io.Reader) (*Artifact, error) {
	if !resultName.MatchString(name) {
		return nil, &ErrValidation{Field: "name", Message: "1 to 128 characters from A-Z a-z 0-9 . _ + -, not beginning with a dot"}
	}
	// Checked before the transfer, and again when it is over.
	mayAdd := func(b *Build, size int64) error {
		files, bytes := 1, size
		for _, list := range []returned{asResult, onFailure} {
			for _, a := range *list.files(b) {
				if a.Name != name || list.folder != to.folder {
					files, bytes = files+1, bytes+a.SizeBytes
				}
			}
		}
		switch {
		case b.Status.Terminal() || from.Round < b.GivenBack:
			return ErrInvalidTransition
		case len(to.patterns(b)) == 0:
			return &ErrValidation{Field: to.field, Message: "this build returns nothing"}
		case files > s.limits.BuildFiles || bytes > s.limits.BuildBytes:
			return fmt.Errorf("%w: the results of a build may be %d files with %s together",
				ErrTooLarge, s.limits.BuildFiles, megabytes(s.limits.BuildBytes))
		}
		return nil
	}
	b, err := s.store.GetByIDInternal(ctx, id)
	if err == nil && from.Round > b.GivenBack {
		// The file comes before the report that another Mac has the build now.
		b, err = s.takeBack(ctx, b, from.Round)
	}
	if err != nil {
		return nil, err
	}
	if err := mayAdd(b, max(size, 0)); err != nil {
		return nil, err
	}
	place := to.folder + name
	storeFailed := func(why error) {
		if to.folder == asResult.folder {
			s.storeFailed(ctx, id, place, from.Round, why)
		}
	}
	if s.storage == nil {
		storeFailed(ErrNoObjectStore)
		return nil, ErrNoObjectStore
	}
	contentType := "application/octet-stream"
	if strings.HasSuffix(name, ".zip") {
		contentType = "application/zip"
	}
	key := objectPrefix(id) + to.folder + randomHexID() + "/" + name
	f := incoming{
		key: key, place: place, contentType: contentType, buildID: id, workspaceID: b.WorkspaceID,
		sum: sum, size: size, limit: s.limits.Result, what: "a result", body: body,
	}
	if isArchive(name) {
		f.check = s.checkArchive
	}
	defer s.begin(key)()
	size, err = s.upload(ctx, &s.results, f)
	if errors.Is(err, ErrStoreFull) || errors.Is(err, ErrStoreAway) {
		storeFailed(err)
	}
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.stillHas(ctx, id, from); err != nil {
		s.remove(ctx, key)
		return nil, err
	}
	art := Artifact{Name: name, SizeBytes: size, Key: key, ContentType: contentType, SHA256: sum, UploadedAt: s.now(),
		BuildID: id, ProviderID: from.ProviderID, AttemptID: from.AttemptID, Round: from.Round}
	var old []string
	_, err = s.store.Update(ctx, id, func(curr *Build) error {
		old = nil
		if err := mayAdd(curr, size); err != nil {
			return err
		}
		files := to.files(curr)
		*files = append(slices.DeleteFunc(*files, func(a Artifact) bool {
			if a.Name == name {
				old = append(old, a.Key)
			}
			return a.Name == name
		}), art)
		curr.Statement = nil
		delete(curr.StoreFailed, place)
		return nil
	})
	if err != nil {
		s.remove(ctx, key)
		return nil, err
	}
	for _, k := range old {
		s.remove(ctx, k)
	}
	return &art, nil
}

// storeFailed records why our store did not take a file of the build or did not give it
// out, so that nobody pays for a build that ends by it (charged). A nil why takes that
// back: the file went through after all.
func (s *Service) storeFailed(ctx context.Context, id, place string, round int, why error) {
	_, err := s.store.Update(context.WithoutCancel(ctx), id, func(curr *Build) error {
		if curr.Status.Terminal() || curr.GivenBack != round {
			return ErrInvalidTransition
		}
		delete(curr.StoreFailed, place)
		if why != nil && len(curr.StoreFailed) <= MaxResults {
			if curr.StoreFailed == nil {
				curr.StoreFailed = map[string]string{}
			}
			curr.StoreFailed[place] = why.Error()
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrInvalidTransition) {
		s.logger.Error("it is not recorded how our store did, and what this build costs depends on it",
			slog.String("build_id", id), slog.String("error", err.Error()))
	}
}

// stillHas asks workloads-svc whether the Mac has lost the build while its file came in. A
// transfer can take an hour, and here that is known only from the next report. A Mac
// loses a build also because it is no longer trusted, and then the file must not count.
func (s *Service) stillHas(ctx context.Context, id string, from Origin) error {
	st, err := s.dispatcher.Lookup(ctx, id)
	switch {
	case errors.Is(err, workloadclient.ErrUnknownBuild):
		return nil // there is nothing to compare with
	case err != nil:
		return fmt.Errorf("whether the Mac still has the build: %w", err)
	case st.GivenBack > from.Round || Status(st.Status).Terminal():
		return ErrInvalidTransition
	}
	return nil
}

// OpenResult returns a file for the customer.
func (s *Service) OpenResult(ctx context.Context, workspaceID, id, name string) (*Artifact, io.ReadSeekCloser, error) {
	return s.open(ctx, asResult, workspaceID, id, name)
}

// OpenOnFailure returns a file of ArtifactsOnFailure for the customer.
func (s *Service) OpenOnFailure(ctx context.Context, workspaceID, id, name string) (*Artifact, io.ReadSeekCloser, error) {
	return s.open(ctx, onFailure, workspaceID, id, name)
}

func (s *Service) open(ctx context.Context, from returned, workspaceID, id, name string) (*Artifact, io.ReadSeekCloser, error) {
	b, err := s.store.Get(ctx, workspaceID, id)
	if err != nil {
		return nil, nil, err
	}
	files := *from.files(b)
	i := slices.IndexFunc(files, func(a Artifact) bool { return a.Name == name })
	if i < 0 {
		return nil, nil, ErrNoSuchFile
	}
	if s.storage == nil {
		return nil, nil, ErrNoObjectStore
	}
	f, _, err := s.storage.Open(ctx, files[i].Key)
	switch {
	case errors.Is(err, s3artifact.ErrNotFound):
		err = ErrNoSuchFile // the bucket may have a rule of its own
	case err != nil && ctx.Err() == nil:
		err = s.away(files[i].Key, err)
	}
	return &files[i], f, err
}

// dropSource deletes the source of a build that has ended. ReapStale repeats it
// until it succeeds.
func (s *Service) dropSource(ctx context.Context, b *Build) {
	err := ErrNoObjectStore
	if s.storage != nil {
		err = s.storage.DeletePrefix(ctx, objectPrefix(b.ID)+"source/")
	}
	// The build ended before its source had arrived: an upload that is still under way
	// writes its object after this. So look once more when it has to be over.
	underWay := b.SourceSHA256 == "" && b.SourceSeenAt != nil && s.now().Sub(*b.SourceSeenAt) <= transferLimit
	if err == nil && !underWay {
		err = s.store.Release(ctx, objectPrefix(b.ID)+"source/")
	}
	if err == nil && !underWay {
		_, err = s.store.Update(ctx, b.ID, func(curr *Build) error {
			curr.SourceKey = ""
			return nil
		})
	}
	if err != nil {
		s.logger.Warn("source not deleted yet, will be tried again",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// purgeFailures is after how many builds that could not be purged Purge ends. One must
// not keep all later ones for ever; with many the store itself is away.
const purgeFailures = 10

// Sweep deletes what the transfers of stopped pods have left, and what could not be deleted
// before.
func (s *Service) Sweep(ctx context.Context) error {
	if s.storage == nil {
		return nil
	}
	keys, err := s.store.Unclaimed(ctx, s.now().Add(-silent), 100)
	if err != nil {
		return err
	}
	var failed []error
	for _, key := range keys {
		if _, ours := s.onTheirWay.Load(key); ours {
			continue // it could not be touched
		}
		if err := s.drop(ctx, key); err != nil {
			_ = s.store.Touch(ctx, key) // the next time others come first
			failed = append(failed, err)
		}
		if len(failed) == purgeFailures || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(failed...)
}

// KeepForGood is the time for Keep that never comes: something shows the results that has no
// last day itself.
var KeepForGood = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// Keep keeps the results of a build at least until then, also after the retention time.
// nil ends that.
func (s *Service) Keep(ctx context.Context, id string, until *time.Time) error {
	_, err := s.store.Update(ctx, id, func(b *Build) error {
		if until != nil && (b.Purging || b.PurgedAt != nil || b.OwnerGone) {
			return ErrNoSuchFile
		}
		b.KeepUntil = until
		return nil
	})
	return err
}

// Purge deletes results and logs that are older than the retention time, and those of an account
// that is gone, and the keys of orders after KeyLife.
func (s *Service) Purge(ctx context.Context) error {
	if err := s.store.ForgetOrders(ctx); err != nil {
		return err
	}
	failed := map[string]error{}
	for {
		expired, err := s.store.ListExpired(ctx, s.now().Add(-s.retention), 100)
		if err != nil {
			return err
		}
		// Those that failed are in the list again.
		expired = slices.DeleteFunc(expired, func(b *Build) bool { return failed[b.ID] != nil })
		if len(expired) == 0 {
			return errors.Join(slices.Collect(maps.Values(failed))...)
		}
		for _, b := range expired {
			if err := s.purge(ctx, b); err != nil {
				failed[b.ID] = fmt.Errorf("purge build %s: %w", b.ID, err)
			}
			if len(failed) == purgeFailures || ctx.Err() != nil {
				return errors.Join(slices.Collect(maps.Values(failed))...)
			}
		}
	}
}

var errKept = errors.New("a link needs the results")

// purge deletes the files of a build. Since it was listed somebody may have made a link that needs
// them. So the build says first that they go, in one step with a last look at KeepUntil: Keep
// comes before that step or is refused.
func (s *Service) purge(ctx context.Context, b *Build) error {
	_, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		if curr.KeepUntil != nil && curr.KeepUntil.After(s.now()) {
			return errKept
		}
		curr.Purging = true
		return nil
	})
	if errors.Is(err, errKept) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.storage != nil {
		if err := s.storage.DeletePrefix(ctx, objectPrefix(b.ID)); err != nil {
			return err
		}
	} else if len(b.Artifacts)+len(b.ArtifactsOnFailure) > 0 {
		return ErrNoObjectStore
	}
	if err := errors.Join(s.store.Release(ctx, objectPrefix(b.ID)), s.store.DeleteLogs(ctx, b.ID)); err != nil {
		return err
	}
	_, err = s.store.Update(ctx, b.ID, func(curr *Build) error {
		now := s.now()
		curr.PurgedAt = &now
		curr.Errors = nil   // they are a part of the log
		if curr.OwnerGone { // its credit is settled, so nobody asks any more who ordered it
			curr.Artifacts, curr.ArtifactsOnFailure, curr.StoreFailed = nil, nil, nil
			curr.SubmittedByUserID, curr.Nonce, curr.SourceSHA256 = "", "", ""
			return nil
		}
		if len(curr.Artifacts)+len(curr.ArtifactsOnFailure) > 0 {
			curr.Artifacts, curr.ArtifactsOnFailure, curr.Statement = nil, nil, nil
			curr.ResultsNote = "the results were deleted after " + days(s.retention)
		}
		return nil
	})
	return err
}

// JobDetails is what the Mac needs to know beyond what workloads-svc stores.
type JobDetails struct {
	// BuildID is for the statement of the Mac: the number that the customer knows.
	BuildID       string            `json:"build_id"`
	Source        string            `json:"source"`
	SourceSHA256  string            `json:"source_sha256,omitempty"`
	SourceSize    int64             `json:"source_size_bytes,omitempty"`
	Env           map[string]string `json:"env"`
	Secrets       map[string]string `json:"secrets"`
	ArtifactPaths []string          `json:"artifact_paths"`
	// ArtifactPathsOnFailure is read by a program on a Mac that has the route for it.
	ArtifactPathsOnFailure []string `json:"artifact_paths_on_failure,omitempty"`
	TimeoutSecs            int      `json:"timeout_secs"`
	// XcodeVersion is empty for Android.
	XcodeVersion string `json:"xcode_version,omitempty"`
	Nonce        string `json:"nonce,omitempty"`
}

// Job returns the details of a build for the Mac that is about to get it.
// workloads-svc asks for them, and only for a Mac that may have them.
func (s *Service) Job(ctx context.Context, id string) (*JobDetails, error) {
	b, err := s.store.GetByIDInternal(ctx, id)
	if err != nil {
		return nil, err
	}
	if b.Status.Terminal() {
		return nil, ErrInvalidTransition
	}
	if s.notAnew != nil {
		if used, err := s.notAnew(ctx, id); err != nil {
			return nil, err
		} else if used {
			return nil, ErrInvalidTransition
		}
	}
	if err := s.mayStart(ctx, b); err != nil {
		return nil, err
	}
	secrets, err := s.secrets(ctx, b)
	if errors.Is(err, errSecretsUnreadable) {
		s.logger.Error("build ended: its secrets cannot be decrypted; was the key changed?",
			slog.String("build_id", id), slog.String("error", err.Error()))
		updated, err := s.applyStatus(ctx, id, statusUpdate{
			next: StatusFailed, exitCode: -1, abandoned: true, withdraw: true,
			note: "the secrets of this build can no longer be read on our side; submit it again",
		})
		if err != nil {
			return nil, err
		}
		s.withdraw(ctx, updated)
		return nil, ErrInvalidTransition
	}
	if err != nil {
		return nil, err
	}
	job := &JobDetails{
		BuildID: b.ID, Source: b.Source, SourceSHA256: b.SourceSHA256, SourceSize: b.SourceSize,
		Env: map[string]string{}, Secrets: map[string]string{}, ArtifactPaths: append([]string{}, b.ArtifactPaths...),
		ArtifactPathsOnFailure: b.ArtifactPathsOnFailure,
		TimeoutSecs:            cmp.Or(b.TimeoutSecs, DefaultTimeoutSecs), Nonce: b.Nonce,
	}
	if b.Platform != PlatformAndroid {
		job.XcodeVersion, _, _ = xcode.Resolve(b.ordered())
	}
	maps.Copy(job.Env, b.EnvVars)
	maps.Copy(job.Secrets, secrets)
	if b.SigningTeamID != "" {
		job.Env["IOGRID_SIGNING_TEAM_ID"] = b.SigningTeamID
	}
	return job, nil
}
