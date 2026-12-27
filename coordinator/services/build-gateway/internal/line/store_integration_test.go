//go:build integration

package line

import (
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestANumberOnlyGrowsAndAKeyIsSpentOnce(t *testing.T) {
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := NewStore(pool)
	for range 2 {
		if err := s.EnsureSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM program_lines WHERE provider_id IN ('one', 'two')`); err != nil {
		t.Fatal(err)
	}

	first, key, err := s.Take(ctx, "one", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Take(ctx, "two", key); !errors.Is(err, ErrKey) {
		t.Fatalf("the key of another computer: %v", err)
	}
	// Of many who come with one key at the same time, one gets in.
	var won sync.Map
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			if n, next, err := s.Take(ctx, "one", key); err == nil {
				won.Store(n, next)
			} else if !errors.Is(err, ErrKey) {
				t.Error(err)
			}
		})
	}
	all.Wait()
	count, second := 0, uint64(0)
	won.Range(func(n, next any) bool {
		count, second, key = count+1, n.(uint64), next.(string)
		return true
	})
	if count != 1 || second <= first {
		t.Fatalf("%d got in with one key, the number went from %d to %d", count, first, second)
	}

	// A program that has started anew has no key and gets in all the same. The one before notices it.
	third, _, err := s.Take(ctx, "one", "")
	if err != nil || third <= second {
		t.Fatalf("without a key: %d after %d, %v", third, second, err)
	}
	if _, _, err := s.Take(ctx, "one", key); !errors.Is(err, ErrKey) {
		t.Fatalf("a key from before the start: %v", err)
	}
	for n, want := range map[uint64]bool{first: false, second: false, third: true} {
		if got, err := s.Sign(ctx, "one", n); err != nil || got != want {
			t.Errorf("a sign of life of line %d: newest %v, %v", n, got, err)
		}
	}
	seen, err := s.Seen(ctx, []string{"one", "nobody"})
	if err != nil || len(seen) != 1 || seen["one"].IsZero() {
		t.Fatalf("seen: %v, %v", seen, err)
	}
}
