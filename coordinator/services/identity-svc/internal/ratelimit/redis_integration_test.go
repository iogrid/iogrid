//go:build integration

package ratelimit

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// replicas asks one after the other, as the replicas of a service do.
type replicas struct {
	all  []*RedisLimiter
	next *atomic.Int64
}

func (r replicas) Allow(ctx context.Context, window time.Duration, limits ...Limit) (string, error) {
	return r.all[int(r.next.Add(1))%len(r.all)].Allow(ctx, window, limits...)
}

func (r replicas) GiveBack(ctx context.Context, limits ...Limit) error {
	return r.all[int(r.next.Add(1))%len(r.all)].GiveBack(ctx, limits...)
}

func TestRedisLimiter(t *testing.T) {
	url := os.Getenv("REDIS_URL")
	if url == "" {
		t.Skip("REDIS_URL is not set")
	}
	r := replicas{next: new(atomic.Int64)}
	for range 2 {
		l, err := NewRedis(url, "iogrid:test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Client.Close() })
		r.all = append(r.all, l)
	}
	limiterTests(t, r)
}

func newRedis(t *testing.T) *RedisLimiter {
	url := os.Getenv("REDIS_URL")
	if url == "" {
		t.Skip("REDIS_URL is not set")
	}
	l, err := NewRedis(url, "iogrid:test:"+rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Client.Close() })
	return l
}

// The first call of a window sets its end, and no later one moves it.
func TestRedisLimiter_TheEndStays(t *testing.T) {
	l, ctx := newRedis(t), context.Background()
	const pause = 50 * time.Millisecond
	for i := range 4 { // the last one is refused
		if reached, err := l.Allow(ctx, time.Minute, Limit{"k", 3}); err != nil || (reached == "") != (i < 3) {
			t.Fatalf("call %d: %q, %v", i+1, reached, err)
		}
		time.Sleep(pause)
		if i == 1 { // given back and taken again: that moves the end neither
			if err := l.GiveBack(ctx, Limit{"k", 3}); err != nil {
				t.Fatal(err)
			}
			if reached, err := l.Allow(ctx, time.Minute, Limit{"k", 3}); err != nil || reached != "" {
				t.Fatalf("again: %q, %v", reached, err)
			}
		}
		if left := l.Client.PTTL(ctx, l.Prefix+":k").Val(); left <= 0 || left > time.Minute-time.Duration(i+1)*pause {
			t.Errorf("after call %d the window ends in %s", i+1, left)
		}
	}
}

func TestRedisLimiter_ACountWithoutAnEndGetsOne(t *testing.T) {
	l, ctx := newRedis(t), context.Background()
	for name, calls := range map[string]int{"full": 7, "not full": 1} {
		if err := l.Client.Set(ctx, l.Prefix+":"+name, calls, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if reached, err := l.Allow(ctx, time.Minute, Limit{name, 3}); err != nil || (reached == "") != (calls < 3) {
			t.Errorf("%s: %q, %v", name, reached, err)
		}
		if left := l.Client.PTTL(ctx, l.Prefix+":"+name).Val(); left <= 0 || left > time.Minute {
			t.Errorf("%s: the count ends in %s", name, left)
		}
	}
}

// A server that takes the connection and never answers holds nobody longer than
// they want to wait.
func TestRedisLimiter_AServerThatHangs(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	l := &RedisLimiter{Client: redis.NewClient(&redis.Options{Addr: ln.Addr().String(), ContextTimeoutEnabled: true})}
	t.Cleanup(func() { _ = l.Client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if _, err := l.Allow(ctx, time.Minute, Limit{"k", 1}); !errors.Is(err, ErrLimiterUnavailable) {
		t.Errorf("%v, want ErrLimiterUnavailable", err)
	}
	if err := l.GiveBack(ctx, Limit{"k", 1}); !errors.Is(err, ErrLimiterUnavailable) {
		t.Errorf("%v, want ErrLimiterUnavailable", err)
	}
	if waited := time.Since(begin); waited > 2*time.Second {
		t.Errorf("waited %s", waited)
	}
}
