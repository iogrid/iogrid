//go:build integration

package store

import (
	"context"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgres_EndedSessionsContract(t *testing.T) {
	runEndedSessionsContract(t, newPostgresStore)
}

// newBusyPostgres is newPostgresFixture with enough connections for the
// goroutines of a test to really meet in the database.
func newBusyPostgres(t *testing.T) *Postgres {
	t.Helper()
	small, cleanup := newPostgresFixture(t)
	cfg := small.Config()
	cleanup()
	cfg.MaxConns = 32
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &Postgres{pool: pool}
}

func (p *Postgres) count(t *testing.T, where string, args ...any) (n int) {
	t.Helper()
	if err := p.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM vpn_sessions WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestPostgresCreateMobileSession_SameDeviceAtOnce: a device that asks many
// times at once, on two providers, keeps exactly one session, and every other
// one is ended once.
func TestPostgresCreateMobileSession_SameDeviceAtOnce(t *testing.T) {
	p, customer := newBusyPostgres(t), uuid.New()
	providers := []uuid.UUID{{42, 1}, {99, 1}}

	const requests = 64
	var mu sync.Mutex
	replaced := 0
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ended, err := p.CreateMobileSession(context.Background(), mobileSession(providers[i%2], customer, custKey1))
			if err != nil {
				t.Errorf("connect: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			replaced += ended.Replaced
		}()
	}
	wg.Wait()
	if live := p.count(t, `terminated_at IS NULL`); live != 1 {
		t.Errorf("%d live sessions of one device, want 1", live)
	}
	if ended := p.count(t, `exit_reason = $1`, ExitReasonReplaced); ended != requests-1 || replaced != ended {
		t.Errorf("%d sessions ended, %d reported, want %d", ended, replaced, requests-1)
	}
}

// TestPostgresCreateMobileSession_ReclaimAtOnce: every address is held by a
// long expired session and more devices ask than there are addresses.
func TestPostgresCreateMobileSession_ReclaimAtOnce(t *testing.T) {
	p, provider := newBusyPostgres(t), uuid.UUID{42, 1}
	f := endedFixture{bindFixture: bindFixture{t: t, ctx: context.Background(), st: p}}
	for y := innerIPFirstY; y <= innerIPLastY; y++ {
		f.add(provider, uuid.New(), uuid.NewString(), y, -InnerIPReclaimAfter-time.Hour)
	}

	const requests = innerIPPoolSize + 48
	var mu sync.Mutex
	got := map[string]bool{}
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ip, err := connect(context.Background(), p, provider)
			if err != nil {
				if !strings.Contains(err.Error(), "exhausted") {
					t.Errorf("connect: %v", err)
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if got[ip] {
				t.Errorf("%s given out twice", ip)
			}
			got[ip] = true
		}()
	}
	wg.Wait()
	if len(got) != innerIPPoolSize {
		t.Errorf("%d devices connected, want %d", len(got), innerIPPoolSize)
	}
	if n := p.count(t, `exit_reason = $1`, ExitReasonInnerIPReclaimed); n != innerIPPoolSize {
		t.Errorf("%d expired sessions ended, want %d", n, innerIPPoolSize)
	}
	if n := p.count(t, `terminated_at IS NULL`); n != innerIPPoolSize {
		t.Errorf("%d live sessions, want %d", n, innerIPPoolSize)
	}
}

// TestPostgresCreateMobileSession_Mixed has devices reconnect to random, nearly
// full providers. All their sessions are long expired, so any of them can also
// be the one that has to give up its address to another device at the same
// moment. Nothing may deadlock and no address may be held twice.
func TestPostgresCreateMobileSession_Mixed(t *testing.T) {
	p := newBusyPostgres(t)
	ctx := context.Background()
	providers := []uuid.UUID{{42, 1}, {99, 1}, {7, 1}}
	f := endedFixture{bindFixture: bindFixture{t: t, ctx: ctx, st: p}}
	const free = 8
	for _, provider := range providers {
		f.fill(provider, innerIPFirstY+free)
	}

	const devices, rounds = 32, 25
	var mu sync.Mutex
	var total EndedSessions
	var wg sync.WaitGroup
	for d := 0; d < devices; d++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			customer := uuid.New()
			for r := 0; r < rounds; r++ {
				s := mobileSession(providers[rand.Intn(len(providers))], customer, custKey1)
				*s.ExpiresAt = time.Now().UTC().Add(-InnerIPReclaimAfter - time.Hour)
				ended, err := p.CreateMobileSession(ctx, s)
				if err != nil {
					// Every candidate may be locked by a device that is
					// just leaving it. The app then tries again.
					if !strings.Contains(err.Error(), "exhausted") {
						t.Errorf("connect: %v", err)
					}
					continue
				}
				if err := p.UpdateSessionMetrics(ctx, s.ID, 1, 1, 0, 0); err != nil {
					t.Errorf("metrics: %v", err)
				}
				mu.Lock()
				total.Replaced += ended.Replaced
				total.Reclaimed += ended.Reclaimed
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if total.Replaced == 0 || total.Reclaimed == 0 {
		t.Errorf("ended %+v: the test did not cover both", total)
	}
	if n := p.count(t, `terminated_at IS NOT NULL`); n != total.Replaced+total.Reclaimed {
		t.Errorf("%d sessions ended, %+v reported", n, total)
	}
	if n := p.count(t, `terminated_at IS NULL AND customer_wg_public_key = $1`, custKey1); n > len(providers)*free {
		t.Errorf("%d devices hold a session, but there are only %d addresses for them", n, len(providers)*free)
	}
	if n := p.count(t, `terminated_at IS NULL AND expires_at > NOW()`); n != len(providers)*(innerIPPoolSize-free) {
		t.Errorf("%d unexpired sessions left, want %d", n, len(providers)*(innerIPPoolSize-free))
	}
	var twice int
	if err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM (
		SELECT 1 FROM vpn_sessions WHERE terminated_at IS NULL GROUP BY inner_ip HAVING COUNT(*) > 1) d`).Scan(&twice); err != nil {
		t.Fatal(err)
	}
	if twice != 0 {
		t.Errorf("%d addresses held twice", twice)
	}
}
