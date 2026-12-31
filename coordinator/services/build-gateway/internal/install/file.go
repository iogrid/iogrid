package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

// fileOf returns the file for the phone out of a build, and makes it if there is none.
func (s *Service) fileOf(ctx context.Context, b *builds.Build, result string, wait time.Duration) (*File, error) {
	if b.Status != builds.StatusSucceeded {
		return nil, ErrNotFinished
	}
	pick := choose
	if b.Platform == builds.PlatformAndroid {
		pick = chooseAndroid
	}
	art, err := pick(b.Artifacts, result)
	if err != nil {
		// The results go after some days. The file may still be there.
		if kept, stored := s.kept(ctx, b.ID, result); stored != nil {
			return nil, stored
		} else if kept != nil {
			_, err := s.trusted(ctx, kept.ProviderID, kept.Facts.StartedAt, kept.Facts.BuiltAt)
			return kept, err
		}
		return nil, err
	}
	facts, err := s.factsOf(ctx, b, art)
	if err != nil {
		return nil, err
	}
	// Also if the person hangs up at this moment: a file that is begun needs somebody at work on
	// it, or its maker can begin no other one for some minutes.
	whole, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	f, created, err := s.Store.Begin(whole, &File{
		ID: newID(), WorkspaceID: b.WorkspaceID, BuildID: b.ID, Result: art.Name, ResultSHA256: art.SHA256,
		ProviderID: art.ProviderID, AttemptID: art.AttemptID, State: Making, Facts: facts, MadeAt: s.Now(),
	}, s.Now().Add(-silent))
	if err != nil {
		return nil, err
	}
	if created {
		// It goes on if the person does not wait for the answer. The copy is for the work, f
		// for the answer.
		work := *f
		ctx, stop := context.WithCancel(s.running)
		s.stops.Store(f.ID, stop)
		s.making.Go(func() {
			defer s.stops.Delete(work.ID)
			defer stop()
			s.make(ctx, stop, &work, b, art.SizeBytes)
		})
	}
	return s.wait(ctx, f, wait)
}

// factsOf is what is known of a result before anybody has looked into it. It returns
// ErrNotTrusted if the machine that built it was none that we trust.
func (s *Service) factsOf(ctx context.Context, b *builds.Build, art *builds.Artifact) (Facts, error) {
	var began time.Time
	if b.StartedAt != nil {
		began = *b.StartedAt
	}
	facts := Facts{SourceSHA256: b.SourceSHA256, StartedAt: began, BuiltAt: art.UploadedAt}
	if b.FinishedAt != nil {
		facts.BuiltAt = *b.FinishedAt
	}
	ended := facts.BuiltAt
	if art.UploadedAt.After(ended) {
		ended = art.UploadedAt
	}
	since, err := s.trusted(ctx, art.ProviderID, began, ended)
	if err != nil {
		return Facts{}, err
	}
	facts.MacTrustedAt = since
	if b.Platform == builds.PlatformAndroid {
		facts.Platform = b.Platform
	}
	if commit.MatchString(b.GitRef) {
		facts.Commit = b.GitRef
	}
	return facts, nil
}

// commit is the full name of one, which nobody can move like that of a branch or a tag.
var commit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (s *Service) kept(ctx context.Context, buildID, result string) (*File, error) {
	files, err := s.Store.ReadyFiles(ctx, buildID)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f *File) bool { return result != "" && f.Result != result })
	if len(files) != 1 {
		return nil, nil
	}
	return files[0], nil
}

// choose returns the result with the app. The program on a Mac packs a folder as <name>.zip.
func choose(results []builds.Artifact, name string) (*builds.Artifact, error) {
	if name != "" {
		for i := range results {
			if results[i].Name == name {
				return &results[i], nil
			}
		}
		return nil, builds.ErrNoSuchFile
	}
	for _, ending := range []string{".xcarchive.zip", ".ipa", ".app.zip"} {
		var found *builds.Artifact
		for i := range results {
			if !strings.HasSuffix(results[i].Name, ending) {
				continue
			}
			if found != nil {
				return nil, fmt.Errorf("%w: %s or %s, for example", ErrSeveralApps, found.Name, results[i].Name)
			}
			found = &results[i]
		}
		if found != nil {
			return found, nil
		}
	}
	return nil, ErrNoApp
}

// room says whether there is room for u. A maker who has no more than the part that everybody
// has for sure is never told that the store is full: what the others keep above theirs has a
// limit of its own, so they cannot take that part away.
func (s *Service) room(u Usage) error {
	sure, common := s.Limits.StoredBytes/50, s.Limits.StoredBytes/10*3
	taken := max(0, u.Customer-sure)
	inParts := min(u.Customer, sure)
	for _, n := range u.Others {
		taken += max(0, n-sure)
		inParts += min(n, sure)
	}
	// Half of the store is meant for phones: the common part, and this one.
	if meant := s.Limits.StoredBytes/2 - common; inParts > meant/10*8 {
		s.Logger.Warn("the makers use most of the room that each of them has for sure; the store has to grow with their number",
			slog.Int64("used_mb", inParts>>20), slog.Int64("meant_mb", meant>>20))
	}
	switch {
	case u.Customer > s.Limits.CustomerBytes:
		return ErrTooMuchStored
	case u.Customer <= sure:
		return nil
	case taken > common || u.All > s.Limits.StoredBytes:
		s.Logger.Warn("the store has no room for another app of a maker with much in it", slog.Int64("common_mb", taken>>20),
			slog.Int64("common_limit_mb", common>>20), slog.Int64("used_mb", u.All>>20), slog.Int64("limit_mb", s.Limits.StoredBytes>>20))
		return ErrStoreFull
	}
	return nil
}

// wait asks the store until the file is ready: another replica may be at work on it.
func (s *Service) wait(ctx context.Context, f *File, wait time.Duration) (*File, error) {
	enough := time.After(wait)
	// A small app is ready at once, a large one takes minutes.
	for pause := 25 * time.Millisecond; ; pause = min(2*pause, time.Second) {
		switch f.State {
		case Ready:
			return f, nil
		case Refused:
			if f.Refusal.Code == notSigned {
				return nil, ErrNotSigned
			}
			return nil, f.Refusal
		case Stopping, Gone:
			return nil, f.whyGone()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-enough:
			return nil, ErrMaking
		case <-time.After(pause):
		}
		next, err := s.Store.File(ctx, f.ID)
		if errors.Is(err, ErrNoFile) {
			return nil, ErrStoreAway // nobody knows any more why; a file says it for a minute
		}
		if err != nil {
			return nil, err
		}
		f = next
	}
}

func (f *File) whyGone() error {
	if f.Refusal == nil {
		return ErrStoreAway
	}
	switch f.Refusal.Code {
	case noRoom:
		return fmt.Errorf("%w%s", ErrTooMuchStored, f.Refusal.Detail)
	case storeFull:
		return ErrStoreFull
	case withdrawn:
		return ErrWithdrawn
	case replaced:
		return ErrFileReplaced
	}
	return ErrStoreAway
}

// make fills f and stores what became of it. stop ends ctx.
func (s *Service) make(ctx context.Context, stop func(), f *File, b *builds.Build, size int64) {
	s.making.Go(func() { s.keepAlive(ctx, stop, f.ID) })
	began := time.Now()
	var rights Rights
	// The places are given out in the order in which the files came, and a maker has one of
	// them at a time (Begin). So the makers take turns, whoever asks most often.
	err := s.places.Acquire(ctx, 1)
	if err == nil {
		defer s.places.Release(1)
		work, cancel := context.WithTimeout(ctx, makeLimit)
		defer cancel()
		began = time.Now()
		if f.isAndroid() {
			err = s.fillAndroid(work, f, b, size)
		} else {
			rights, err = s.fill(work, f, b, size)
		}
	}
	s.conclude(ctx, f, rights, err, began)
}

// conclude stores what became of f, which err says, and returns whether it is kept.
func (s *Service) conclude(ctx context.Context, f *File, rights Rights, err error, began time.Time) bool {
	log := s.Logger.With(slog.String("file_id", f.ID), slog.String("build_id", f.BuildID))
	var problem *archive.Problem
	f.State = Gone
	switch {
	case err == nil:
		f.State = Ready
		log.Info("the file for "+f.phone()+" is ready", slog.Int64("bytes", f.Bytes), slog.Duration("took", time.Since(began)))
	case errors.As(err, &problem):
		f.State, f.Refusal = Refused, problem
		log.Info("this app cannot be installed on "+f.phone(), slog.String("reason", problem.Code))
	case errors.Is(err, ErrNotSigned):
		f.State, f.Refusal = Refused, &archive.Problem{Code: notSigned}
		log.Info("nobody has signed this app yet")
	case isOfSender(err):
		log.Info("a signed app did not come whole", slog.String("error", err.Error()))
	case errors.Is(err, ErrTooMuchStored):
		f.Refusal = &archive.Problem{Code: noRoom, Detail: s.largest(ctx, f.WorkspaceID)}
		log.Info("the maker has no room for this app")
	case errors.Is(err, ErrStoreFull):
		f.Refusal = &archive.Problem{Code: storeFull}
	case errors.Is(err, s3artifact.ErrFull):
		log.Error("the object store takes nothing more, although there should be room; is its quota, or its disk, smaller than BUILD_GATEWAY_MAX_STORED_MB?",
			slog.String("error", err.Error()))
		f.Refusal = &archive.Problem{Code: storeFull}
	case errors.Is(err, ErrNoFile), ctx.Err() != nil:
		// The program ends, or the file was given up from outside: its maker has withdrawn it, or
		// another replica took us for dead.
		log.Info("the file for " + f.phone() + " is not made any further")
	default:
		log.Error("the file for "+f.phone()+" could not be made", slog.String("error", err.Error()))
	}
	return s.finish(ctx, f, rights)
}

// isOfSender: whoever sent the file has to send it again.
func isOfSender(err error) bool {
	return errors.Is(err, builds.ErrTooLarge) || errors.Is(err, builds.ErrChecksum) || errors.Is(err, builds.ErrBrokenOff)
}

// largest says what a maker could withdraw.
func (s *Service) largest(ctx context.Context, makerID string) string {
	files, err := s.Store.Largest(ctx, makerID, 3)
	if err != nil {
		s.Logger.Warn("what takes the room of a maker is not known", slog.String("error", err.Error()))
	}
	var each []string
	for _, f := range files {
		each = append(each, fmt.Sprintf("%s %s of the build %s (%d MB)", f.Facts.App.Name, f.Facts.App.Version, f.BuildID, (f.Bytes+1<<20-1)>>20))
	}
	if each == nil {
		return ""
	}
	return ". The most is kept for " + strings.Join(each, ", ")
}

// finish stores what became of f, also when the program is about to end. A file that was given up
// from outside, by its maker or by another replica, is deleted by us: we were at work on it, and
// what was there before may be deleted already.
func (s *Service) finish(ctx context.Context, f *File, r Rights) (kept bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if f.State != Ready && f.Bytes > 0 {
		// Room was kept for it, so a part of it may be in the store. If that cannot be deleted
		// now, the room stays taken until the sweep has done it.
		if err := s.Storage.DeletePrefix(ctx, prefix(f.ID)); err != nil {
			s.Logger.Warn("a file that was not finished may still be there", slog.String("file_id", f.ID), slog.String("error", err.Error()))
		} else {
			f.Bytes = 0
		}
	}
	kept, gone, err := s.Store.Finish(ctx, f, r)
	if err != nil {
		// It counts as being made until it was silent for a while, and is then deleted.
		s.Logger.Warn("what became of a file for a phone is not stored", slog.String("file_id", f.ID), slog.String("error", err.Error()))
		return false
	}
	if !kept {
		gone = append(gone, f.ID)
	}
	s.clear(ctx, gone)
	return kept
}

// keepAlive tells the other replicas that f is still being made, and ends the work if they
// have given it up.
func (s *Service) keepAlive(ctx context.Context, giveUp func(), id string) {
	tick := time.NewTicker(touchEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			switch ours, err := s.Store.TouchFile(ctx, id); {
			case err != nil && ctx.Err() == nil:
				s.Logger.Warn("the work on a file could not be marked as alive", slog.String("file_id", id), slog.String("error", err.Error()))
			case err == nil && !ours:
				giveUp()
				return
			}
		}
	}
}

// errCutOff ends the reader or the writer of a file when the other one has failed. It must not
// be io.ErrUnexpectedEOF: the S3 client takes that for the regular end of a file.
var errCutOff = errors.New("the other end has failed")

// fill makes the object of f, and finds out what f says about it.
func (s *Service) fill(ctx context.Context, f *File, b *builds.Build, size int64) (Rights, error) {
	lists, err := s.lists(ctx, b)
	if err != nil {
		return Rights{}, err
	}
	_, from, err := s.Builds.OpenResult(ctx, b.WorkspaceID, b.ID, f.Result)
	if err != nil {
		return Rights{}, fmt.Errorf("open the result: %w", err)
	}
	defer func() { _ = from.Close() }()
	app, err := archive.Open(from, size)
	if err != nil {
		return Rights{}, err
	}
	// Now it is known which app it is, and how much of the archive that is.
	key, _ := AppKey(builds.PlatformIOS, app.BundleID)
	if err := s.Store.KeepRoom(ctx, f.ID, key, app.Bytes, s.room); err != nil {
		return Rights{}, err
	}
	f.Bytes = app.Bytes
	if err := s.unchanged(from, f); err != nil {
		return Rights{}, err
	}

	// One reads and packs, the other one stores. Nothing holds the whole file. The store keeps
	// it only if the end of the pipe is a regular one, so an app that is refused, also for its
	// last byte, leaves nothing.
	out, in := io.Pipe()
	sum := sha256.New()
	written := &counter{}
	type packed struct {
		app      *archive.App
		programs []archive.Program
		err      error
	}
	done := make(chan packed, 1)
	go func() {
		facts, programs, err := app.Repack(io.MultiWriter(in, sum, written))
		if err != nil {
			in.CloseWithError(errCutOff)
		} else {
			err = in.Close()
		}
		done <- packed{facts, programs, err}
	}()
	stored := s.Storage.Put(ctx, f.key(), "application/octet-stream", out)
	out.CloseWithError(errCutOff)
	p := <-done
	var problem *archive.Problem
	switch {
	case errors.As(p.err, &problem):
		return Rights{}, problem
	case p.err != nil || stored != nil:
		return Rights{}, errors.Join(p.err, stored)
	}
	f.Facts.App, f.SHA256, f.Bytes = *p.app, hex.EncodeToString(sum.Sum(nil)), written.n
	return rightsOf(p.programs, lists), nil
}

// unchanged reads the whole result and compares it with what the Mac delivered.
func (s *Service) unchanged(from io.ReadSeeker, f *File) error {
	sum := sha256.New()
	_, err := from.Seek(0, io.SeekStart)
	if err == nil {
		_, err = io.Copy(sum, from)
	}
	if err != nil {
		return fmt.Errorf("read the result: %w", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != f.ResultSHA256 {
		return s.notDelivered(f)
	}
	return nil
}

func (s *Service) notDelivered(f *File) error {
	s.Logger.Error("a result in the store is not the one that the Mac delivered", slog.String("build_id", f.BuildID), slog.String("result", f.Result))
	return &archive.Problem{Code: archive.Damaged, Detail: "it is not the file any more that the Mac delivered; build it again"}
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}
