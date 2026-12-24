//go:build integration

package ratelimit

import (
	"context"
	"crypto/rand"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newRedis(t *testing.T) *RedisLimiter {
	t.Helper()
	url := os.Getenv("REDIS_URL")
	if url == "" {
		t.Skip("REDIS_URL is not set")
	}
	l, err := NewRedis(url, "iogrid:test:"+rand.Text()) // the server keeps the counts of an earlier run
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Client.Close() })
	return l
}

// The window has a fixed end: a try in between does not move it.
func TestRedisLimiter_TheWindowHasAFixedEnd(t *testing.T) {
	l, ctx := newRedis(t), context.Background()
	const most, window = 3, time.Second
	begin := time.Now()
	for i := range most {
		if ok, _, err := l.Allow(ctx, "k", most, window); err != nil || !ok {
			t.Fatalf("call %d: %v, %v", i+1, ok, err)
		}
	}
	last := window
	for {
		ok, retry, err := l.Allow(ctx, "k", most, window)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			break
		}
		if retry <= 0 || retry > last {
			t.Fatalf("after %s the end is %s away, a moment ago it was %s", time.Since(begin), retry, last)
		}
		if last = retry; time.Since(begin) > 5*window {
			t.Fatal("the end moved")
		}
		time.Sleep(window / 20)
	}
	if took := time.Since(begin); took < window-10*time.Millisecond {
		t.Errorf("the window ended after %s", took)
	}
	// A new window has begun, with this call in it.
	for i := range most {
		if ok, _, err := l.Allow(ctx, "k", most, time.Minute); err != nil || ok != (i < most-1) {
			t.Errorf("call %d of the next window: %v, %v", i+2, ok, err)
		}
	}
}

func TestRedisLimiter_ACountWithoutAnEndGetsOne(t *testing.T) {
	l, ctx := newRedis(t), context.Background()
	if err := l.Client.Set(ctx, l.Prefix+":k", 7, 0).Err(); err != nil {
		t.Fatal(err)
	}
	ok, retry, err := l.Allow(ctx, "k", 3, time.Minute)
	if ok || err != nil || retry != time.Minute {
		t.Errorf("%v, %s, %v", ok, retry, err)
	}
	if left := l.Client.PTTL(ctx, l.Prefix+":k").Val(); left <= 0 || left > time.Minute {
		t.Errorf("the count ends in %s", left)
	}
}

func TestRedisLimiter_ManyCallsAtOnce(t *testing.T) {
	l := newRedis(t)
	var passed atomic.Int64
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if ok, _, err := l.Allow(context.Background(), "k", 7, time.Minute); err != nil {
				t.Error(err)
			} else if ok {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if passed.Load() != 7 {
		t.Errorf("%d of 50 calls, want 7", passed.Load())
	}
}
