package proof

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/room"
)

// memory keeps the records of a test. testRecords holds it to the same rules as the database.
type memory struct {
	mu         sync.Mutex
	challenges map[[2]string]madeUp
	rooms      map[string]aRoom
	proofs     map[string]string // the last word about a computer
}

type madeUp struct {
	sum [32]byte
	at  time.Time
}

type aRoom struct {
	provider string
	pass     room.Pass
}

func newMemory() *memory {
	return &memory{challenges: map[[2]string]madeUp{}, rooms: map[string]aRoom{}, proofs: map[string]string{}}
}

func (m *memory) Challenge(_ context.Context, providerID, run string, sum [32]byte, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[[2]string{providerID, run}] = madeUp{sum, now}
	return nil
}

func (m *memory) Use(_ context.Context, providerID, run string, sum [32]byte, since time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at := [2]string{providerID, run}
	c, ok := m.challenges[at]
	if !ok || c.sum != sum {
		return false, nil
	}
	delete(m.challenges, at)
	return c.at.After(since), nil
}

func (m *memory) Shown(_ context.Context, providerID, kind string, is shown, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proofs[providerID] = kind + ": " + string(is.level)
	return nil
}

func (m *memory) Refused(_ context.Context, providerID, kind, why string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proofs[providerID] = kind + ": refused, " + why
	return nil
}

func (m *memory) Keep(_ context.Context, providerID string, p room.Pass) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rooms[p.Run]
	switch {
	case !ok:
	case r.provider != providerID || r.pass.Order != p.Order || !bytes.Equal(r.pass.Room, p.Room) || r.pass.Level != p.Level:
		return ErrOtherRoom
	case !r.pass.Until.After(p.From):
		return ErrRoomOver
	case r.pass.Until.After(p.Until):
		p.Until = r.pass.Until
	}
	m.rooms[p.Run] = aRoom{providerID, p}
	return nil
}

func TestRecords_Memory(t *testing.T) {
	testRecords(t, newMemory(), func(*testing.T) string { return uuid.NewString() })
}

// testRecords are the rules for every kind of Records. computer makes one that is known.
func testRecords(t *testing.T, records Records, computer func(*testing.T) string) {
	now := time.Unix(1_800_000_000, 0).UTC()
	key := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	passOf := func(run string, at time.Time) room.Pass {
		return room.Pass{Order: anOrder, Run: run, Room: key(4), Level: room.Sealed, Checked: true, Version: "0.1.10", From: at, Until: at.Add(room.Longest)}
	}
	keep := func(t *testing.T, provider string, p room.Pass, want error) {
		t.Helper()
		if err := records.Keep(t.Context(), provider, p); !errors.Is(err, want) {
			t.Errorf("the answer is %v, want %v", err, want)
		}
	}

	t.Run("a challenge is good once, for its run and computer, for two minutes", func(t *testing.T) {
		mine, others := computer(t), computer(t)
		run, sum := newID(), sha256.Sum256([]byte("a"))
		use := func(provider, run string, sum [32]byte, at time.Time, want bool) {
			t.Helper()
			if ok, err := records.Use(t.Context(), provider, run, sum, at.Add(-challengeLasts)); err != nil || ok != want {
				t.Errorf("%v, %v, want %v", ok, err, want)
			}
		}
		make := func(sum [32]byte) {
			t.Helper()
			if err := records.Challenge(t.Context(), mine, run, sum, now); err != nil {
				t.Fatal(err)
			}
		}
		make(sum)
		use(others, run, sum, now, false)
		use(mine, newID(), sum, now, false)
		use(mine, run, sha256.Sum256([]byte("b")), now, false)
		use(mine, run, sum, now.Add(challengeLasts-time.Second), true)
		use(mine, run, sum, now, false)
		make(sum)
		use(mine, run, sum, now.Add(challengeLasts), false)
		make(sum)
		make(sha256.Sum256([]byte("c")))
		use(mine, run, sum, now, false)
	})

	t.Run("a room is renewed as it is and in no other way", func(t *testing.T) {
		mine, others, run := computer(t), computer(t), newID()
		keep(t, mine, passOf(run, now), nil)
		keep(t, mine, passOf(run, now.Add(5*time.Minute)), nil)
		later := passOf(run, now.Add(14*time.Minute))
		keep(t, others, later, ErrOtherRoom)
		for name, change := range map[string]func(*room.Pass){
			"another key":   func(p *room.Pass) { p.Room = key(5) },
			"a lower level": func(p *room.Pass) { p.Level = room.Standard },
			"a higher one":  func(p *room.Pass) { p.Level = room.EncryptedMemory },
			"another order": func(p *room.Pass) { p.Order = newID() },
		} {
			p := later
			change(&p)
			t.Run(name, func(t *testing.T) { keep(t, mine, p, ErrOtherRoom) })
		}
		later.Checked, later.Version = false, "0.1.11"
		keep(t, mine, later, nil)
	})

	t.Run("a room that was not renewed does not come back", func(t *testing.T) {
		mine, run := computer(t), newID()
		keep(t, mine, passOf(run, now), nil)
		keep(t, mine, passOf(run, now.Add(room.Longest)), ErrRoomOver)
		keep(t, mine, passOf(run, now.Add(room.Longest-time.Second)), nil)
	})

	t.Run("two computers that ask at once do not get the same run", func(t *testing.T) {
		run := newID()
		var all sync.WaitGroup
		var mu sync.Mutex
		opened := 0
		for range 8 {
			provider := computer(t)
			all.Go(func() {
				err := records.Keep(t.Context(), provider, passOf(run, now))
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					opened++
				} else if !errors.Is(err, ErrOtherRoom) {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if opened != 1 {
			t.Errorf("%d computers have the room", opened)
		}
	})

	t.Run("what a computer has shown", func(t *testing.T) {
		mine := computer(t)
		for range 2 {
			if err := records.Refused(t.Context(), mine, "made-up", "the protection is off", now); err != nil {
				t.Fatal(err)
			}
			if err := records.Shown(t.Context(), mine, "made-up", shown{room.Sealed, "0.1.10"}, now); err != nil {
				t.Fatal(err)
			}
		}
	})
}
