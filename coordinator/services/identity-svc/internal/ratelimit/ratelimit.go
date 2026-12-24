// Package ratelimit is the fixed-window rate limiter of the mails with a
// sign-in link. A window begins with the first call that is let through and
// ends after its time, whatever comes meanwhile.
package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Limit is how many calls one count lets through in a window.
type Limit struct {
	Key  string
	Most int
}

// Limiter is the interface every rate-limit consumer talks to. The
// production impl uses Redis; tests substitute an in-memory variant.
type Limiter interface {
	// Allow counts a call that is within all of its limits, in each of them, and
	// otherwise in none: who is refused uses up nothing, neither for themselves
	// nor for others. reached is the key of the first limit that refuses the
	// call, and empty when it is counted.
	Allow(ctx context.Context, window time.Duration, limits ...Limit) (reached string, err error)
	// GiveBack takes a call that Allow has counted out of these counts again. A
	// count whose window has ended has nothing to give back.
	GiveBack(ctx context.Context, limits ...Limit) error
}

// ErrLimiterUnavailable wraps any underlying transport / connection error
// so callers can decide whether to fail open or closed.
var ErrLimiterUnavailable = errors.New("ratelimit: limiter unavailable")

// RedisLimiter is the production implementation: all replicas of a service
// have one count.
type RedisLimiter struct {
	Client *redis.Client
	// Prefix is prepended to every key so this limiter's namespace is
	// isolated from other Redis users.
	Prefix string
}

// NewRedis builds a RedisLimiter. URL is a redis:// connection string.
func NewRedis(url string, prefix string) (*RedisLimiter, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, errors.New("REDIS_URL is not a valid address") // err would quote it
	}
	return &RedisLimiter{Client: redis.NewClient(opts), Prefix: prefix}, nil
}

// take looks at every count and then raises them all. A script runs alone, so no
// other call comes between. ARGV: the window in milliseconds, then the limits.
// A count without an end gets one. It returns which limit is reached, from 1.
var take = redis.NewScript(`
for i, key in ipairs(KEYS) do
  if redis.call('PTTL', key) == -1 then redis.call('PEXPIRE', key, ARGV[1]) end
  if tonumber(redis.call('GET', key) or '0') >= tonumber(ARGV[i + 1]) then return i end
end
for _, key in ipairs(KEYS) do
  if redis.call('INCR', key) == 1 then redis.call('PEXPIRE', key, ARGV[1]) end
end
return 0`)

var giveBack = redis.NewScript(`
for _, key in ipairs(KEYS) do
  if tonumber(redis.call('GET', key) or '0') > 0 then redis.call('DECR', key) end
end
return 1`)

// Allow implements Limiter.
func (l *RedisLimiter) Allow(ctx context.Context, window time.Duration, limits ...Limit) (string, error) {
	if l == nil || l.Client == nil {
		// Fail open when no limiter wired (dev mode without Redis).
		return "", nil
	}
	args := []any{window.Milliseconds()}
	for _, limit := range limits {
		args = append(args, limit.Most)
	}
	reached, err := take.Run(ctx, l.Client, l.keys(limits), args...).Int()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrLimiterUnavailable, err)
	}
	if reached == 0 {
		return "", nil
	}
	return limits[reached-1].Key, nil
}

// GiveBack implements Limiter.
func (l *RedisLimiter) GiveBack(ctx context.Context, limits ...Limit) error {
	if l == nil || l.Client == nil {
		return nil
	}
	if err := giveBack.Run(ctx, l.Client, l.keys(limits)).Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrLimiterUnavailable, err)
	}
	return nil
}

func (l *RedisLimiter) keys(limits []Limit) []string {
	keys := make([]string, len(limits))
	for i, limit := range limits {
		keys[i] = l.Prefix + ":" + limit.Key
	}
	return keys
}

// --- in-memory limiter (tests / dev) --------------------------------------

// MemoryLimiter is a process-local fallback used by tests. It is NOT safe
// across pods — production paths always use RedisLimiter.
type MemoryLimiter struct {
	mu      sync.Mutex
	buckets map[string]memBucket
}

type memBucket struct {
	count   int
	expires time.Time
}

// NewMemory constructs an in-memory limiter.
func NewMemory() *MemoryLimiter {
	return &MemoryLimiter{buckets: make(map[string]memBucket)}
}

// Allow implements Limiter.
func (m *MemoryLimiter) Allow(_ context.Context, window time.Duration, limits ...Limit) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, limit := range limits {
		b := m.buckets[limit.Key]
		if !now.Before(b.expires) {
			b = memBucket{expires: now.Add(window)}
			m.buckets[limit.Key] = b
		}
		if b.count >= limit.Most {
			return limit.Key, nil
		}
	}
	for _, limit := range limits {
		b := m.buckets[limit.Key]
		b.count++
		m.buckets[limit.Key] = b
	}
	return "", nil
}

// GiveBack implements Limiter.
func (m *MemoryLimiter) GiveBack(_ context.Context, limits ...Limit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, limit := range limits {
		if b := m.buckets[limit.Key]; b.count > 0 && now.Before(b.expires) {
			b.count--
			m.buckets[limit.Key] = b
		}
	}
	return nil
}
