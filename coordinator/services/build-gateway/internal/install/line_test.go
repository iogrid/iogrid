package install

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

// slowQuestions is a Store in which each question of a stranger takes some time.
type slowQuestions struct {
	Store
	file      *File
	takes     time.Duration
	now, most atomic.Int32
}

func (s *slowQuestions) ask(ctx context.Context) error {
	n := s.now.Add(1)
	defer s.now.Add(-1)
	for old := s.most.Load(); n > old && !s.most.CompareAndSwap(old, n); old = s.most.Load() {
	}
	select {
	case <-time.After(s.takes):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *slowQuestions) Link(ctx context.Context, _ Hash) (*Link, error) {
	return &Link{Kind: KindOwn, ExpiresAt: time.Now().Add(time.Hour), File: s.file}, s.ask(ctx)
}

func (s *slowQuestions) Redeem(ctx context.Context, _, _ Hash, _ time.Time) (*Link, Secret, error) {
	return &Link{Kind: KindOwn, File: s.file}, Secret{}, s.ask(ctx)
}

func (s *slowQuestions) Installation(ctx context.Context, _ Hash, _ time.Time) (*Installation, error) {
	return &Installation{Kind: KindOwn, File: s.file}, s.ask(ctx)
}

func (s *slowQuestions) Remove(ctx context.Context, _ Hash) error { return s.ask(ctx) }

func (s *slowQuestions) AddAddress(ctx context.Context, _, _ Hash, _, _ time.Time, _ int) error {
	return s.ask(ctx)
}

func (s *slowQuestions) Address(ctx context.Context, _ Hash, _ time.Time) (*File, error) {
	return s.file, s.ask(ctx)
}

func (s *slowQuestions) Rights(ctx context.Context, _ string) (Rights, error) {
	return Rights{}, s.ask(ctx)
}

func newSlow() (*Service, *slowQuestions) {
	began := time.Now()
	store := &slowQuestions{takes: time.Second, file: &File{State: Ready, ProviderID: "mac", Facts: Facts{StartedAt: began}}}
	return New(Options{Store: store, Storage: s3artifact.NewInMemory(), Trust: func(context.Context, string) (Trust, error) { return Trust{Since: began.Add(-time.Hour)}, nil }}), store
}

// ofStrangers are the calls without an account that ask the database, and how often each does.
var ofStrangers = map[string]struct {
	questions int
	call      func(*Service, context.Context) error
	platform  string // of the file that the database has
}{
	"look": {questions: 1, call: func(s *Service, ctx context.Context) error {
		_, err := s.Lookup(ctx, NewSecret().Reveal())
		return err
	}},
	"use": {questions: 2, call: func(s *Service, ctx context.Context) error {
		_, err := s.Redeem(ctx, NewSecret().Reveal(), nil)
		return err
	}},
	"rights": {questions: 2, call: func(s *Service, ctx context.Context) error {
		_, err := s.Rights(ctx, NewSecret().Reveal())
		return err
	}},
	"current": {questions: 1, call: func(s *Service, ctx context.Context) error {
		_, err := s.Current(ctx, NewSecret().Reveal())
		return err
	}},
	"report": {questions: 1, call: func(s *Service, ctx context.Context) error {
		return s.Report(ctx, NewSecret().Reveal(), "installed", "")
	}},
	"remove": {questions: 1, call: func(s *Service, ctx context.Context) error { return s.Remove(ctx, NewSecret().Reveal()) }},
	"address": {questions: 2, platform: "android", call: func(s *Service, ctx context.Context) error {
		_, err := s.Download(ctx, NewSecret().Reveal())
		return err
	}},
	"file for Android": {questions: 1, call: func(s *Service, ctx context.Context) error {
		_, _, _, err := s.OpenAddress(ctx, NewSecret().Reveal())
		if errors.Is(err, ErrLinkExpired) { // the store has none
			return nil
		}
		return err
	}},
	"file": {questions: 1, call: func(s *Service, ctx context.Context) error {
		_, _, err := s.Open(ctx, NewSecret().Reveal(), "another")
		if errors.Is(err, ErrOtherFile) {
			return nil
		}
		return err
	}},
}

// Every question that a caller without an account can cause stands in the one line.
func TestStrangersStandInOneLine(t *testing.T) {
	for what, c := range ofStrangers {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				s, store := newSlow()
				store.file.Facts.Platform = c.platform
				var all sync.WaitGroup
				many := func(n int, want error) {
					for range n {
						all.Go(func() {
							if err := c.call(s, t.Context()); !errors.Is(err, want) {
								t.Errorf("%v, want %v", err, want)
							}
						})
					}
					all.Wait()
				}
				many(40, nil)
				if took, want := time.Since(began), time.Duration(40*c.questions/strangers)*time.Second; store.most.Load() != strangers || took != want {
					t.Errorf("at most %d at a time, in %s; want %d in %s", store.most.Load(), took, strangers, want)
				}

				// All places are taken for longer than anybody waits.
				if err := s.line.Acquire(t.Context(), strangers); err != nil {
					t.Fatal(err)
				}
				began = time.Now()
				many(3, ErrCrowd)
				if took := time.Since(began); took != 45*time.Second {
					t.Errorf("they have waited %s", took)
				}
				// Whoever goes away is not told that there is a crowd.
				ctx, goAway := context.WithCancel(t.Context())
				time.AfterFunc(time.Second, goAway)
				if err := c.call(s, ctx); !errors.Is(err, context.Canceled) {
					t.Errorf("whoever goes away: %v", err)
				}
			})
		})
	}
}

// A request has a minute. Whoever gets no answer from the database until then hears that he may
// come back, and not that something is broken.
func TestStrangersHearInTime(t *testing.T) {
	for what, c := range ofStrangers {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, store := newSlow()
				store.file.Facts.Platform = c.platform
				wants := func(when string, want time.Duration) {
					t.Helper()
					began := time.Now()
					if err := c.call(s, t.Context()); !errors.Is(err, ErrCrowd) || time.Since(began) != want {
						t.Errorf("%s: %v after %s, want it after %s", when, err, time.Since(began), want)
					}
				}
				store.takes = time.Hour
				wants("a database that stands", 5*time.Second)
				if err := s.line.Acquire(t.Context(), strangers); err != nil {
					t.Fatal(err)
				}
				time.AfterFunc(45*time.Second-1, func() { s.line.Release(strangers) })
				wants("the same at the last moment", 50*time.Second-1)
				if c.questions < 2 {
					return
				}
				// The second question of a call does not wait from the beginning again.
				store.takes = time.Second
				if err := s.line.Acquire(t.Context(), strangers); err != nil {
					t.Fatal(err)
				}
				go func() {
					time.Sleep(30 * time.Second)
					s.line.Release(strangers)
					time.Sleep(500 * time.Millisecond) // the first one has its turn
					_ = s.line.Acquire(t.Context(), strangers)
				}()
				wants("two waits", 45*time.Second)
			})
		})
	}
}

// A question that ends with its caller takes its connection to the database along. Only the use of
// a link ends so: that one should not count when nobody gets the key.
func TestStrangersWhoHangUp(t *testing.T) {
	for what, c := range ofStrangers {
		want := 3 * time.Second
		if what == "use" {
			want = time.Second
		}
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, store := newSlow()
				store.takes, store.file.Facts.Platform = 3*time.Second, c.platform
				ctx, hangUp := context.WithCancel(t.Context())
				defer hangUp()
				began := time.Now()
				first := time.Duration(0)
				if what == "use" {
					first = 3 * time.Second // the look at the link before
				}
				time.AfterFunc(first+time.Second, hangUp)
				if err := c.call(s, ctx); !errors.Is(err, context.Canceled) || time.Since(began) != first+want {
					t.Errorf("%v after %s, want it after %s", err, time.Since(began), first+want)
				}
				synctest.Wait()
				if n := store.now.Load(); n != 0 || !s.line.TryAcquire(strangers) {
					t.Errorf("%d questions go on, or a place is taken for ever", n)
				}
			})
		})
	}
}

// The callers hear only that we are busy. The log says when that is the database, and not in
// thousands of lines.
func TestTheDatabaseStands_OneLineAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		s, store := newSlow()
		s.Logger = slog.New(slog.NewTextHandler(&log, nil))
		wants := func(when string, calls, want int) {
			t.Helper()
			var all sync.WaitGroup
			for range calls {
				all.Go(func() {
					if err := ofStrangers["look"].call(s, t.Context()); !errors.Is(err, ErrCrowd) {
						t.Errorf("%s: %v", when, err)
					}
				})
			}
			all.Wait()
			if n := strings.Count(log.String(), `level=WARN msg="the database does not answer in time`); n != want || n != strings.Count(log.String(), "level=") {
				t.Errorf("%s: %d lines, want %d: %s", when, n, want, &log)
			}
		}
		if err := s.line.Acquire(t.Context(), strangers); err != nil {
			t.Fatal(err)
		}
		wants("only the line is long", 3, 0)
		s.line.Release(strangers)
		store.takes = time.Hour
		wants("the database stands", 20, 1)
		time.Sleep(time.Minute)
		wants("a minute later", 20, 2)
	})
}

// takenBack is a Store whose installation has ended or is removed when somebody asks the second
// time. Its file is gone by then, from the Storage as well.
type takenBack struct {
	Store
	s3artifact.Storage
	end     End
	removed bool
	asked   int
}

func (s *takenBack) Installation(context.Context, Hash, time.Time) (*Installation, error) {
	if s.asked++; s.asked == 1 {
		return &Installation{Kind: KindOwn, File: &File{State: Ready}}, nil
	}
	if s.removed {
		return nil, ErrKeyUnknown
	}
	return &Installation{Kind: KindOwn, End: s.end, File: &File{State: Ready}}, nil
}

func (s *takenBack) Rights(context.Context, string) (Rights, error) { return Rights{}, ErrNoFile }

func (s *takenBack) Open(context.Context, string) (io.ReadSeekCloser, int64, error) {
	return nil, 0, errors.New("no such key")
}

func TestOpen_TakenBackMeanwhile(t *testing.T) {
	for want, s := range map[error]takenBack{ErrWithdrawn: {end: Withdrawn}, ErrReplaced: {end: Replaced}, ErrKeyUnknown: {removed: true}, ErrStoreAway: {}} {
		var log bytes.Buffer
		_, _, err := New(Options{Store: &s, Storage: &s, Logger: slog.New(slog.NewTextHandler(&log, nil))}).Open(t.Context(), NewSecret().Reveal(), "")
		if !errors.Is(err, want) || strings.Contains(log.String(), "ERROR") != (want == ErrStoreAway) {
			t.Errorf("%v, want %v, log: %s", err, want, &log)
		}
	}
}

func TestRights_TakenBackMeanwhile(t *testing.T) {
	for want, s := range map[error]takenBack{ErrWithdrawn: {end: Withdrawn}, ErrReplaced: {end: Replaced}, ErrKeyUnknown: {removed: true}, ErrOtherFile: {}} {
		if _, err := New(Options{Store: &s}).Rights(t.Context(), NewSecret().Reveal()); !errors.Is(err, want) {
			t.Errorf("%v, want %v", err, want)
		}
	}
}

// endsMeanwhile is a Store whose installation ends between its two reads, so that the first look has
// one that goes on with a file that is gone.
type endsMeanwhile struct {
	Store
	end   End
	asked int
}

func (s *endsMeanwhile) Installation(context.Context, Hash, time.Time) (*Installation, error) {
	in := &Installation{Kind: KindOwn, File: &File{State: Gone}}
	if s.asked++; s.asked > 1 {
		in.End = s.end
	}
	return in, nil
}

func TestCurrent_EndsMeanwhile(t *testing.T) {
	for end, want := range map[End]error{Withdrawn: ErrWithdrawn, Replaced: ErrReplaced, "": ErrOtherFile} {
		s := &endsMeanwhile{end: end}
		if _, err := New(Options{Store: s}).Current(t.Context(), NewSecret().Reveal()); !errors.Is(err, want) || s.asked != 2 {
			t.Errorf("%q: %v after %d looks", end, err, s.asked)
		}
	}
}

// The mark of a Mac holds for a build that it began with the mark. After the Mac was set up again it is another
// program, and what the one before had finished under its mark stays what it was.
func TestTrust(t *testing.T) {
	at := func(hour int) time.Time { return time.Date(2026, 12, 30, hour, 0, 0, 0, time.UTC) }
	now := Trust{Since: at(20)}
	again := Trust{Before: []Period{{From: at(2), Until: at(8)}, {From: at(12), Until: at(16)}}}
	both := Trust{Since: at(20), Before: again.Before}
	for what, c := range map[string]struct {
		trust        Trust
		began, ended time.Time
		since        time.Time
	}{
		"trusted now":                          {now, at(21), at(22), at(20)},
		"trusted since it began":               {now, at(20), at(20), at(20)},
		"trusted later":                        {now, at(19), at(21), time.Time{}},
		"nothing known":                        {Trust{}, at(3), at(4), time.Time{}},
		"finished before it was set up again":  {again, at(3), at(8), at(2)},
		"under the second mark":                {again, at(13), at(14), at(12)},
		"over the end of a mark":               {again, at(7), at(9), time.Time{}},
		"over two marks":                       {again, at(7), at(13), time.Time{}},
		"before the mark":                      {again, at(1), at(3), time.Time{}},
		"after it was set up again":            {again, at(9), at(10), time.Time{}},
		"nobody knows when it ended":           {again, at(3), time.Time{}, time.Time{}},
		"looked at once more, an old build":    {both, at(3), at(4), at(2)},
		"looked at once more, in between":      {both, at(17), at(18), time.Time{}},
		"looked at once more, a new build":     {both, at(21), at(22), at(20)},
		"a period without its begin counts no": {Trust{Before: []Period{{Until: at(8)}}}, at(3), at(4), time.Time{}},
	} {
		if got := c.trust.over(c.began, c.ended); !got.Equal(c.since) {
			t.Errorf("%s: trusted since %v, want %v", what, got, c.since)
		}
	}
}

// Whether we trust a Mac is asked while a person waits. That the person has gone is no error of ours.
func TestTrusted_TheCallerHasGone(t *testing.T) {
	var log bytes.Buffer
	s := New(Options{Logger: slog.New(slog.NewTextHandler(&log, nil)), Trust: func(ctx context.Context, _ string) (Trust, error) {
		return Trust{}, errors.Join(io.ErrUnexpectedEOF, ctx.Err())
	}})
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []struct {
		ctx context.Context
		log bool
	}{{gone, false}, {t.Context(), true}} {
		log.Reset()
		if _, err := s.trusted(c.ctx, "mac", time.Now(), time.Now()); !errors.Is(err, ErrTrustUnknown) || strings.Contains(log.String(), "ERROR") != c.log {
			t.Errorf("%v, log: %s", err, &log)
		}
	}
}
