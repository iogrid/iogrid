package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemStore_Pause(t *testing.T) { testPause(t, NewInMemory()) }

// testPause is the contract of SetPaused. The Postgres store runs it too, see store_pg_test.go.
func testPause(t *testing.T, s Store) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := uuid.NewString()
	mac := &Provider{OwnerUserID: owner, DisplayName: "mac"}
	check(s.CreateProvider(ctx, mac))
	want := func(when string, paused bool) time.Time {
		t.Helper()
		p, err := s.GetProvider(ctx, mac.ID)
		check(err)
		it, err := s.Program(ctx, mac.ID)
		check(err)
		heard, err := s.UpdateLastSeen(ctx, mac.ID, mac.PublicKey, time.Now().UTC(), false)
		check(err)
		if p.Paused() != paused || p.Rests() != paused || heard != (Hears{Paused: paused, ByOwner: paused}) || !it.PausedAt.Equal(p.PausedAt) || paused && time.Since(p.PausedAt).Abs() > time.Minute {
			t.Errorf("%s: %v since %v, the heartbeat hears %v, the owner reads %v; want %v", when, p.Paused(), p.PausedAt, heard, it.PausedAt, paused)
		}
		return p.PausedAt
	}
	want("at first", false)

	for who, id := range map[string]string{uuid.NewString(): mac.ID, "me": mac.ID, owner: uuid.NewString()} {
		if err := s.SetPaused(ctx, id, who, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s pauses %s: %v", who, id, err)
		}
	}
	want("nobody but its owner", false)

	check(s.SetPaused(ctx, mac.ID, owner, true))
	since := want("he pauses it", true)
	time.Sleep(2 * time.Millisecond)
	check(s.SetPaused(ctx, mac.ID, owner, true)) // he presses twice
	if again := want("twice", true); !again.Equal(since) {
		t.Errorf("since %v, then since %v", since, again)
	}
	// What the program reports changes nothing.
	p, err := s.GetProvider(ctx, mac.ID)
	check(err)
	p.DisplayName, p.PausedAt = "renamed", time.Time{}
	check(put(ctx, s, p))
	want("after a report", true)

	if err := s.SetPaused(ctx, mac.ID, uuid.NewString(), false); !errors.Is(err, ErrNotFound) {
		t.Errorf("somebody else takes it back: %v", err)
	}
	want("it stands", true)
	check(s.SetPaused(ctx, mac.ID, owner, false))
	want("he takes it back", false)

	// He pauses it at the machine itself. Only its program says that, and what it reports of the
	// machine changes nothing about it.
	for _, says := range []bool{true, false} {
		heard, err := s.UpdateLastSeen(ctx, mac.ID, mac.PublicKey, time.Now().UTC(), says)
		check(err)
		p, err := s.GetProvider(ctx, mac.ID)
		check(err)
		p.SaysPaused = !says
		check(put(ctx, s, p))
		p, err = s.GetProvider(ctx, mac.ID)
		check(err)
		if heard != (Hears{}) || p.Paused() || p.Rests() != says {
			t.Errorf("its program says paused: %v; it rests: %v, the heartbeat hears %v, paused on the website %v", says, p.Rests(), heard, p.Paused())
		}
	}

	// ioGrid stops it. That is above his pause: taking the pause back starts nothing.
	check(s.SetPaused(ctx, mac.ID, owner, true))
	check(s.DeactivateProvider(ctx, mac.ID, "test"))
	check(s.SetPaused(ctx, mac.ID, owner, false))
	if p, err := s.GetProvider(ctx, mac.ID); err != nil || !p.Stopped() || p.Paused() {
		t.Errorf("stopped by ioGrid: %+v, %v", p, err)
	}

	// Whoever removes a machine and adds it again begins anew.
	check(s.SetPaused(ctx, mac.ID, owner, true))
	check(s.RemoveProvider(ctx, owner, mac.ID))
	if p, err := s.GetProvider(ctx, mac.ID); err != nil || p.Paused() {
		t.Errorf("removed: paused %v, %v", p.Paused(), err)
	}
	if err := s.SetPaused(ctx, mac.ID, owner, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("he pauses one that he has removed: %v", err)
	}
}
