//go:build integration

package store

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

func TestTraffic_HowTheConnectionsDid(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, now := context.Background(), time.Now()
	run := uuid.New()
	began := func(ago time.Duration) (uuid.UUID, time.Time) {
		t.Helper()
		id, at := connect(uuid.New()), now.Add(-ago)
		if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = $2 WHERE id = $1`, id, at); err != nil {
			t.Fatal(err)
		}
		return id, at
	}
	told := func(id uuid.UUID, shake *time.Time) {
		t.Helper()
		add(t, tr, machine, run, 1, Measured{SessionID: id, HandshakeAt: shake})
	}
	in := func(at time.Time, d time.Duration) *time.Time { at = at.Add(d); return &at }

	quick, at := began(20 * time.Minute)
	told(quick, in(at, 5*time.Second))
	told(quick, in(at, 6*time.Minute)) // new keys, and no new time
	slow, at := began(20 * time.Minute)
	told(slow, nil)
	told(slow, in(at, 5*time.Minute)) // the first keys, for the report before had none
	late, at := began(20 * time.Minute)
	told(late, in(at, 5*time.Minute)) // connected, and nobody knows since when
	never, at := began(20 * time.Minute)
	told(never, in(at, -time.Minute)) // the phone kept its key from the connection before
	began(20 * time.Minute)           // nobody has said anything
	began(time.Minute)                // too young
	old, at := began(3 * 24 * time.Hour)
	told(old, in(at, time.Second))
	began(8 * 24 * time.Hour)

	day, err := tr.Health(ctx, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if day.Connected != 3 || day.Failed != 1 || day.Unknown != 1 || day.Timed != 2 {
		t.Errorf("the day: %+v", day)
	}
	// Of 5 and 300 seconds.
	if day.Half == nil || math.Abs(*day.Half-152_500) > 50 || math.Abs(*day.Nine-270_500) > 50 {
		t.Errorf("the times of the day: %v %v", *day.Half, *day.Nine)
	}
	// The same against the goal. The one that nobody has said anything of counts as failed, unless its phone was gone at once.
	gone, at := began(20 * time.Minute)
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET terminated_at = $2 WHERE id = $1`, gone, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, why := range []string{RefusedNoComputer, RefusedNoComputer, RefusedNoKind, RefusedFull, RefusedFault, RefusedShareUsed} {
		if err := p.CountRefusal(ctx, "nowhere", why); err != nil {
			t.Fatal(err)
		}
	}
	did, err := tr.Did(ctx, now.Add(-24*time.Hour))
	want := goal.Did{Kind: Connections, Asked: 11, Answered: 2, None: 4, Broken: 3, Late: 1, Left: 1, WholeHalf: 5000, WholeNine: 300_000, Misses: []string{"answered", "whole"}}
	if err != nil || len(did) != 1 || !reflect.DeepEqual(did[0], want) {
		t.Errorf("against the goal: %+v, %v\nwant               %+v", did, err, want)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_refusal_hours SET hour = hour - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	if did, err = tr.Did(ctx, now.Add(-24*time.Hour)); err != nil || did[0].Asked != 6 || did[0].None != 0 {
		t.Errorf("without the refusals of the day before: %+v, %v", did, err)
	}

	week, err := tr.Health(ctx, 7*24*time.Hour)
	if err != nil || week.Connected != 4 || week.Failed != 1 || week.Unknown != 2 || week.Timed != 3 {
		t.Errorf("the week: %+v, %v", week, err)
	}
}

func TestTraffic_WithoutAConnectionThereIsNoTime(t *testing.T) {
	tr, _, _, _ := traffic(t)
	if h, err := tr.Health(context.Background(), 24*time.Hour); err != nil || h != (Health{}) {
		t.Errorf("%+v, %v", h, err)
	}
}

// A report does not wait for whoever is changing a connection, for the phones and the computers wait for each other then.
func TestTraffic_ATimeWaitsForNobody(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	id, run, shake := connect(uuid.New()), uuid.New(), time.Now().Add(time.Second)
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = now() - interval '10 minutes' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	shake = shake.Add(-9 * time.Minute)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT FROM vpn_sessions WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	add(t, tr, machine, run, 1, Measured{SessionID: id, BytesIn: 5, HandshakeAt: &shake})
	if h, err := tr.Health(ctx, time.Hour); err != nil || h.Connected != 1 || h.Timed != 0 {
		t.Errorf("while it is held: %+v, %v", h, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	add(t, tr, machine, run, 1, Measured{SessionID: id, BytesIn: 6, HandshakeAt: &shake})
	if h, err := tr.Health(ctx, time.Hour); err != nil || h.Timed != 1 {
		t.Errorf("with the next report: %+v, %v", h, err)
	}
}
