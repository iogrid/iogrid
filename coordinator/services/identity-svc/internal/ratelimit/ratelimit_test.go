package ratelimit

import (
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// limiterTests hold for every Limiter: here the one in memory, in
// redis_integration_test.go the one with a real server.
func limiterTests(t *testing.T, l Limiter) {
	run := rand.Text() // the server keeps the counts of an earlier run
	key := func(name string) string { return run + ":" + name }
	allow := func(t *testing.T, window time.Duration, limits ...Limit) bool {
		t.Helper()
		reached, err := l.Allow(context.Background(), window, limits...)
		if err != nil {
			t.Fatal(err)
		}
		return reached == ""
	}
	count := func(t *testing.T, n int, window time.Duration, limits ...Limit) (passed int) {
		t.Helper()
		for range n {
			if allow(t, window, limits...) {
				passed++
			}
		}
		return passed
	}

	t.Run("each key has its own count", func(t *testing.T) {
		for _, name := range []string{"alpha", "bravo"} {
			if got := count(t, 5, time.Minute, Limit{key(name), 3}); got != 3 {
				t.Errorf("%s: %d of 5 calls, want 3", name, got)
			}
		}
	})

	t.Run("a call is counted in every limit or in none", func(t *testing.T) {
		caller, a, b := Limit{key("caller"), 4}, Limit{key("a"), 3}, Limit{key("b"), 3}
		if got := count(t, 10, time.Minute, caller, a); got != 3 {
			t.Errorf("%d of 10 calls for a, want 3", got)
		}
		if got := count(t, 10, time.Minute, caller, b); got != 1 {
			t.Errorf("%d of 10 calls for b, want 1: the seven refused ones used up nothing", got)
		}
		if got := count(t, 10, time.Minute, Limit{key("another caller"), 4}, b); got != 2 {
			t.Errorf("%d of 10 calls for b by another caller, want 2", got)
		}
	})

	t.Run("a refusal names the first limit that is reached", func(t *testing.T) {
		a, b, c := Limit{key("first"), 9}, Limit{key("second"), 1}, Limit{key("third"), 1}
		for i, want := range []string{"", b.Key, b.Key} {
			if reached, err := l.Allow(context.Background(), time.Minute, a, b, c); reached != want || err != nil {
				t.Errorf("call %d: %q, %v, want %q", i+1, reached, err, want)
			}
		}
		if reached, err := l.Allow(context.Background(), time.Minute, a, c); reached != c.Key || err != nil {
			t.Errorf("without the second: %q, %v, want %q", reached, err, c.Key)
		}
	})

	t.Run("a window ends after its time, whatever comes meanwhile", func(t *testing.T) {
		const window = 600 * time.Millisecond
		k := Limit{key("window"), 2}
		begin := time.Now()
		if got := count(t, 2, window, k); got != 2 {
			t.Fatalf("%d of 2 calls", got)
		}
		for !allow(t, window, k) {
			if time.Since(begin) > 10*window {
				t.Fatal("the window never ends while somebody asks")
			}
			time.Sleep(window / 20)
		}
		if took := time.Since(begin); took < window {
			t.Errorf("the window ended after %s", took)
		}
	})

	t.Run("a call that is given back can be made again", func(t *testing.T) {
		a, b, never := Limit{key("back a"), 2}, Limit{key("back b"), 3}, Limit{key("never"), 1}
		giveBack := func(limits ...Limit) {
			t.Helper()
			if err := l.GiveBack(context.Background(), limits...); err != nil {
				t.Fatal(err)
			}
		}
		if got := count(t, 5, time.Minute, a, b); got != 2 {
			t.Fatalf("%d of 5 calls, want 2", got)
		}
		giveBack(a, b)
		if got := count(t, 5, time.Minute, a, b); got != 1 {
			t.Errorf("%d of 5 calls after one was given back, want 1", got)
		}
		// More than was counted: no count goes below zero.
		for range 9 {
			giveBack(a, never)
		}
		if got := count(t, 5, time.Minute, a); got != 2 {
			t.Errorf("%d of 5 calls, want 2", got)
		}
		if got := count(t, 5, time.Minute, never); got != 1 {
			t.Errorf("%d of 5 calls of a count that was empty, want 1", got)
		}
		if got := count(t, 5, time.Minute, b); got != 1 {
			t.Errorf("%d of 5 calls of the other count, want 1", got)
		}
	})

	t.Run("a window that has ended gives nothing back", func(t *testing.T) {
		const window = 300 * time.Millisecond
		k := Limit{key("ended"), 1}
		if !allow(t, window, k) {
			t.Fatal("the first call")
		}
		time.Sleep(window + window/3)
		if err := l.GiveBack(context.Background(), k); err != nil {
			t.Fatal(err)
		}
		if got := count(t, 3, time.Minute, k); got != 1 {
			t.Errorf("%d of 3 calls in the next window, want 1", got)
		}
	})

	t.Run("many calls at once", func(t *testing.T) {
		var passed atomic.Int64
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if reached, err := l.Allow(context.Background(), time.Minute, Limit{key("x"), 20}, Limit{key("y"), 7}); err != nil {
					t.Error(err)
				} else if reached == "" {
					passed.Add(1)
				}
			})
		}
		wg.Wait()
		if passed.Load() != 7 {
			t.Errorf("%d of 50 calls, want 7", passed.Load())
		}
		if got := count(t, 20, time.Minute, Limit{key("x"), 20}); got != 13 {
			t.Errorf("%d calls left in the other count, want 13", got)
		}
	})
}

func TestMemoryLimiter(t *testing.T) { limiterTests(t, NewMemory()) }

func TestNilLimiter_FailsOpen(t *testing.T) {
	var l *RedisLimiter
	reached, err := l.Allow(context.Background(), time.Minute, Limit{"k", 1})
	if err != nil {
		t.Fatalf("nil limiter error: %v", err)
	}
	if reached != "" {
		t.Fatalf("nil limiter should fail open")
	}
	if err := l.GiveBack(context.Background(), Limit{"k", 1}); err != nil {
		t.Fatalf("nil limiter error: %v", err)
	}
}
