package install

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// slowQuestions is a Store in which each question of a stranger takes a second.
type slowQuestions struct {
	Store
	file      *File
	now, most atomic.Int32
}

func (s *slowQuestions) ask() {
	n := s.now.Add(1)
	for old := s.most.Load(); n > old && !s.most.CompareAndSwap(old, n); old = s.most.Load() {
	}
	time.Sleep(time.Second)
	s.now.Add(-1)
}

func (s *slowQuestions) Link(context.Context, Hash) (*Link, error) {
	s.ask()
	return &Link{Kind: KindOwn, ExpiresAt: time.Now().Add(time.Hour), File: s.file}, nil
}

func (s *slowQuestions) Redeem(context.Context, Hash, Hash, time.Time) (*Link, Secret, error) {
	s.ask()
	return &Link{Kind: KindOwn, File: s.file}, Secret{}, nil
}

func (s *slowQuestions) Installation(context.Context, Hash, time.Time) (*Installation, error) {
	s.ask()
	return &Installation{Kind: KindOwn, File: s.file}, nil
}

func (s *slowQuestions) Rights(context.Context, string) (Rights, error) {
	s.ask()
	return Rights{}, nil
}

// Every question that a caller without an account can cause stands in the one line.
func TestStrangersStandInOneLine(t *testing.T) {
	for what, c := range map[string]struct {
		questions int // for one call
		call      func(*Service, context.Context) error
	}{
		"look":   {1, func(s *Service, ctx context.Context) error { _, err := s.Lookup(ctx, NewSecret().Reveal()); return err }},
		"use":    {2, func(s *Service, ctx context.Context) error { _, err := s.Redeem(ctx, NewSecret().Reveal()); return err }},
		"rights": {2, func(s *Service, ctx context.Context) error { _, err := s.Rights(ctx, NewSecret().Reveal()); return err }},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				store := &slowQuestions{file: &File{State: Ready, ProviderID: "mac", Facts: Facts{StartedAt: began}}}
				s := New(Options{Store: store, TrustedSince: func(context.Context, string) (time.Time, error) { return began.Add(-time.Hour), nil }})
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
				ctx, goAway := context.WithTimeout(t.Context(), time.Second)
				defer goAway()
				if err := c.call(s, ctx); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrCrowd) {
					t.Errorf("whoever goes away: %v", err)
				}
			})
		})
	}
}
