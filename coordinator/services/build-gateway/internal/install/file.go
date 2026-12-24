package install

import (
	"cmp"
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
)

// fileOf returns the file for the iPhone out of a build, and makes it if there is none.
func (s *Service) fileOf(ctx context.Context, b *builds.Build, result string, wait time.Duration) (*File, error) {
	if b.Status != builds.StatusSucceeded {
		return nil, ErrNotFinished
	}
	art, err := choose(b.Artifacts, result)
	if err != nil {
		// The results go after some days. The file may still be there.
		if kept, stored := s.kept(ctx, b.ID, result); stored != nil {
			return nil, stored
		} else if kept != nil {
			_, err := s.trusted(ctx, kept.ProviderID, kept.Facts.StartedAt)
			return kept, err
		}
		return nil, err
	}
	var began time.Time
	if b.StartedAt != nil {
		began = *b.StartedAt
	}
	since, err := s.trusted(ctx, art.ProviderID, began)
	if err != nil {
		return nil, err
	}
	facts := Facts{SourceSHA256: b.SourceSHA256, StartedAt: began, BuiltAt: art.UploadedAt, MacTrustedAt: since}
	if b.FinishedAt != nil {
		facts.BuiltAt = *b.FinishedAt
	}
	if commit.MatchString(b.GitRef) {
		facts.Commit = b.GitRef
	}
	f, created, err := s.Store.Begin(ctx, &File{
		ID: newID(), WorkspaceID: b.WorkspaceID, BuildID: b.ID, Result: art.Name, ResultSHA256: art.SHA256,
		ProviderID: art.ProviderID, AttemptID: art.AttemptID, State: Making, Bytes: art.SizeBytes + slack, Facts: facts, MadeAt: s.Now(),
	}, s.Now().Add(-silent), s.room)
	if err != nil {
		return nil, err
	}
	if created {
		select {
		case s.places <- struct{}{}:
			// It goes on if the person does not wait for the answer. The copy is for the
			// work, f for the answer.
			work := *f
			s.making.Go(func() {
				defer func() { <-s.places }()
				s.make(&work, b, art.SizeBytes)
			})
		default:
			f.State = Gone
			s.finish(ctx, f)
			return nil, ErrBusy
		}
	}
	return s.wait(ctx, f, wait)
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

func (s *Service) room(u Usage) error {
	switch {
	case u.Customer > s.Limits.CustomerBytes:
		return ErrTooMuchStored
	case u.Installs > s.Limits.StoredBytes/2 || u.All > s.Limits.StoredBytes:
		s.Logger.Warn("the store has no room for another app", slog.Int64("apps_mb", u.Installs>>20),
			slog.Int64("used_mb", u.All>>20), slog.Int64("limit_mb", s.Limits.StoredBytes>>20))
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
			return nil, f.Refusal
		case Gone:
			return nil, ErrStoreAway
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
			return nil, ErrStoreAway // it failed, and what was left of it is deleted
		}
		if err != nil {
			return nil, err
		}
		f = next
	}
}

// make fills f and stores what became of it.
func (s *Service) make(f *File, b *builds.Build, size int64) {
	ctx, cancel := context.WithTimeout(s.running, makeLimit)
	defer cancel()
	s.making.Go(func() { s.keepAlive(ctx, cancel, f.ID) })
	began := time.Now()
	log := s.Logger.With(slog.String("file_id", f.ID), slog.String("build_id", f.BuildID))
	err := s.fill(ctx, f, b, size)
	var problem *archive.Problem
	switch {
	case err == nil:
		f.State = Ready
		log.Info("the file for the iPhone is ready", slog.Int64("bytes", f.Bytes), slog.Duration("took", time.Since(began)))
	case errors.As(err, &problem):
		f.State, f.Refusal, f.Bytes = Refused, problem, 0
		log.Info("this app cannot be installed on an iPhone", slog.String("reason", problem.Code))
	default:
		f.State = Gone
		log.Error("the file for the iPhone could not be made", slog.String("error", err.Error()))
	}
	s.finish(ctx, f)
}

// finish stores what became of f, also when the program is about to end.
func (s *Service) finish(ctx context.Context, f *File) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	kept, err := s.Store.Finish(ctx, f)
	if err != nil {
		// It counts as being made until it was silent for a while, and is then deleted.
		s.Logger.Warn("what became of a file for the iPhone is not stored", slog.String("file_id", f.ID), slog.String("error", err.Error()))
		return
	}
	if !kept && f.State == Ready {
		// Another replica took us for gone, and may have deleted what was there by then.
		if err := s.Storage.DeletePrefix(ctx, prefix(f.ID)); err != nil {
			s.Logger.Error("a file that nobody knows is left in the store", slog.String("key", f.key()), slog.String("error", err.Error()))
		}
	}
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
func (s *Service) fill(ctx context.Context, f *File, b *builds.Build, size int64) error {
	var err error
	if f.Facts.Rights, f.Facts.RightsKnown, err = s.rights(ctx, b); err != nil {
		return err
	}
	_, from, err := s.Builds.OpenResult(ctx, b.WorkspaceID, b.ID, f.Result)
	if err != nil {
		return fmt.Errorf("open the result: %w", err)
	}
	defer func() { _ = from.Close() }()

	// One reads and packs, the other one stores. Nothing holds the whole file. The store keeps
	// it only if the end of the pipe is a regular one, so an app that is refused, also for its
	// last byte, leaves nothing.
	out, in := io.Pipe()
	sum := sha256.New()
	written := &counter{}
	type packed struct {
		app *archive.App
		err error
	}
	done := make(chan packed, 1)
	go func() {
		app, err := archive.Repack(from, size, io.MultiWriter(in, sum, written))
		if err != nil {
			in.CloseWithError(errCutOff)
		} else {
			err = in.Close()
		}
		done <- packed{app, err}
	}()
	stored := s.Storage.Put(ctx, f.key(), "application/octet-stream", out)
	out.CloseWithError(errCutOff)
	p := <-done
	var problem *archive.Problem
	switch {
	case errors.As(p.err, &problem):
		return problem
	case p.err != nil || stored != nil:
		return errors.Join(p.err, stored)
	}
	f.Facts.App, f.SHA256, f.Bytes = *p.app, hex.EncodeToString(sum.Sum(nil)), written.n
	return nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// Right is one that an app was built for, by the name that Apple gives it.
type Right struct {
	Name string `json:"name"`
	// FreeAccount: also a person without a paid membership gets it from Apple. Without a
	// right the app starts, and what needs the right does not work.
	FreeAccount bool `json:"free_account"`
}

// freeRights are those that Apple gives to an account without a paid membership.
var freeRights = []string{
	// These three are in every profile.
	"application-identifier", "com.apple.developer.team-identifier", "get-task-allow",
	"com.apple.developer.default-data-protection", "com.apple.developer.healthkit", "com.apple.developer.healthkit.access",
	"com.apple.developer.healthkit.background-delivery", "com.apple.developer.homekit", "com.apple.developer.maps",
	"com.apple.external-accessory.wireless-configuration", "com.apple.security.application-groups", "inter-app-audio",
	"keychain-access-groups",
}

// rights reads the names of the rights from the .entitlements that the build returned beside
// the app, of the app and its extensions together. known is false without one that can be
// read: then nobody may say that the app needs none.
func (s *Service) rights(ctx context.Context, b *builds.Build) (all []Right, known bool, err error) {
	for _, a := range b.Artifacts {
		if !strings.HasSuffix(a.Name, ".entitlements") {
			continue
		}
		names, ok, err := s.names(ctx, b, a.Name)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			s.Logger.Info("an .entitlements file cannot be read", slog.String("build_id", b.ID))
			return nil, false, nil
		}
		known = true
		for _, name := range names {
			all = append(all, Right{Name: archive.OneLine(name, 100), FreeAccount: slices.Contains(freeRights, name)})
		}
	}
	slices.SortFunc(all, func(a, b Right) int { return cmp.Compare(a.Name, b.Name) })
	return slices.Compact(all), known, nil
}

func (s *Service) names(ctx context.Context, b *builds.Build, result string) ([]string, bool, error) {
	_, f, err := s.Builds.OpenResult(ctx, b.WorkspaceID, b.ID, result)
	if err != nil {
		return nil, false, fmt.Errorf("open the rights: %w", err)
	}
	defer func() { _ = f.Close() }()
	return archive.Names(f)
}
