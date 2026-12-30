//go:build integration

package signinhelp

import (
	"crypto/rand"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func hash() (h Hash) {
	_, _ = rand.Read(h[:])
	return h
}

func newStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := NewStore(pool)
	for range 2 {
		if err := s.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestPhonesOfATicket(t *testing.T) {
	s, ctx := newStore(t), t.Context()
	ticket, first, second, third := hash(), hash(), hash(), hash()
	add := func(phone, ticket Hash, most int, want bool) {
		t.Helper()
		if is, err := s.Add(ctx, phone, ticket, most); err != nil || is != want {
			t.Errorf("%v, %v, want %v", is, err, want)
		}
	}
	mac := func(phone Hash, known bool, place []byte) {
		t.Helper()
		is, at, err := s.Mac(ctx, phone)
		if err != nil || is != known || !slices.Equal(at, place) {
			t.Errorf("%v at %x, %v, want %v at %x", is, at, err, known, place)
		}
	}
	mac(first, false, nil)
	add(first, ticket, 2, true)
	mac(first, true, nil)
	add(second, ticket, 2, true)
	add(third, ticket, 2, false)
	mac(third, false, nil)
	// Again is no second one, and another ticket has its own count.
	add(first, ticket, 2, true)
	add(third, hash(), 1, true)
	// Also when a ticket is good for fewer now.
	add(second, ticket, 1, true)

	place := hash()
	if err := s.Was(ctx, first, place); err != nil {
		t.Fatal(err)
	}
	mac(first, true, place[:])
	mac(second, true, nil)
	place = hash()
	if err := s.Was(ctx, first, place); err != nil {
		t.Fatal(err)
	}
	mac(first, true, place[:])
	if err := s.Was(ctx, hash(), place); err != nil {
		t.Errorf("one that nobody knows: %v", err)
	}
}

// However many come at the same moment, with however many calls each: never one too many.
func TestTheSameMoment(t *testing.T) {
	s := newStore(t)
	for range 30 {
		ticket := hash()
		var let atomic.Int32
		var all sync.WaitGroup
		start := make(chan struct{})
		for range 6 {
			phone := hash()
			var in atomic.Int32
			var its sync.WaitGroup
			for range 3 {
				its.Go(func() {
					<-start
					switch is, err := s.Add(t.Context(), phone, ticket, 2); {
					case err != nil:
						t.Error(err)
					case is:
						in.Add(1)
					}
				})
			}
			all.Go(func() {
				its.Wait()
				if n := in.Load(); n != 0 && n != 3 {
					t.Errorf("one iPhone heard yes %d of 3 times", n)
				} else if n == 3 {
					let.Add(1)
				}
			})
		}
		close(start)
		all.Wait()
		if n := let.Load(); n != 2 {
			t.Fatalf("%d iPhones got in with a ticket for 2", n)
		}
	}
}
