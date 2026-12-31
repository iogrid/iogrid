//go:build integration

package store

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

func TestPostgres_HowTheBuildsDid(t *testing.T) {
	pool, done := newPostgresPool(t)
	defer done()
	wipeAndMigrate(t, pool)
	ctx := t.Context()
	s := NewPostgres(pool).(*pgStore)
	// Each was ordered ago, waited and ran so many seconds; -1: it did not come so far.
	order := func(kind, status, result, ago string, waited, ran int, more ...string) {
		t.Helper()
		labels, android := "{}", ""
		if len(more) == 2 {
			labels, android = more[0], more[1]
		}
		if _, err := pool.Exec(ctx, `INSERT INTO workloads (id, type, status, result, labels, android_build_spec, submitted_at, started_at, finished_at)
			SELECT $1, $2, $3, NULLIF($4, '')::jsonb, $5::jsonb, NULLIF($6, '')::jsonb, at,
			       CASE WHEN $8 >= 0 THEN at + make_interval(secs => $8) END, CASE WHEN $9 >= 0 THEN at + make_interval(secs => GREATEST($8, 0) + $9) END
			  FROM (SELECT now() - $7::interval AS at) x`, uuid.NewString(), kind, status, result, labels, android, ago, waited, ran); err != nil {
			t.Fatal(err)
		}
	}
	order("ios_build", "succeeded", `{"TerminalStatus": "succeeded"}`, "3 hours", 10, 300)
	order("ios_build", "succeeded", ``, "2 hours", 30, 500)
	order("ios_build", "failed", `{"Failure": "command"}`, "2 hours", 20, 60)
	order("ios_build", "timed_out", `{"Failure": "time_limit"}`, "2 hours", 20, 60)
	order("ios_build", "failed", `{"Failure": "machine"}`, "2 hours", 20, 60)
	order("ios_build", "timed_out", `{"Abandoned": true}`, "2 hours", -1, 60)
	order("ios_build", "failed", `{"ExitCode": 1, "Abandoned": false}`, "2 hours", 20, 60) // an old program says no word
	order("ios_build", "cancelled", ``, "2 hours", -1, 5)
	order("ios_build", "queued", ``, "1 minute", -1, -1)
	order("ios_build", "succeeded", ``, "3 days", 40, 700)
	order("ios_build", "succeeded", ``, "8 days", 4000, 7000)
	order("android_build", "succeeded", ``, "1 hour", 5, 100, `{}`, `{"Demo": false}`)
	// Phones in the browser and everything else are no builds.
	order("ios_build", "failed", `{"Failure": "machine"}`, "1 hour", 5, 900, `{"demo": "true"}`, ``)
	order("android_build", "failed", `{"Failure": "machine"}`, "1 hour", 5, 900, `{}`, `{"Demo": true}`)
	order("program", "failed", `{"Failure": "machine"}`, "1 hour", 5, 900)

	day, err := s.BuildHealth(ctx, 24*time.Hour)
	if err != nil || len(day) != 2 || day[0].Kind != "ios_build" || day[1].Kind != "android_build" {
		t.Fatalf("the day: %+v, %v", day, err)
	}
	is := func(name string, got *float64, want float64) {
		t.Helper()
		if got == nil {
			t.Errorf("%s: not there, want %v", name, want)
		} else if math.Abs(*got-want) > 0.01 {
			t.Errorf("%s: %v, want %v", name, *got, want)
		}
	}
	ios := day[0]
	is("half waited", ios.WaitHalf, 20)
	is("nine of ten waited", ios.WaitNine, 25)
	is("half ran", ios.RunHalf, 400)
	is("nine of ten ran", ios.RunNine, 480)
	ios.WaitHalf, ios.WaitNine, ios.RunHalf, ios.RunNine = nil, nil, nil, nil
	if want := (BuildHealth{Kind: "ios_build", Ordered: 9, Succeeded: 2, Theirs: 2, Ours: 2, Unknown: 1, Cancelled: 1, Open: 1}); ios != want {
		t.Errorf("the day: %+v, want %+v", ios, want)
	}
	if a := day[1]; a.Ordered != 1 || a.Succeeded != 1 {
		t.Errorf("Android: %+v", a)
	}

	// What nothing of the customer stopped, against the goal. The one that waits for a minute is not late yet.
	order("ios_build", "queued", ``, "11 minutes", -1, -1)
	order("ios_build", "running", ``, "11 minutes", 1, -1)
	did, err := s.BuildsDid(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || len(did) != 2 {
		t.Fatalf("against the goal: %+v, %v", did, err)
	}
	if want := (goal.Did{Kind: "ios_build", Asked: 7, Answered: 2, Broken: 3, Late: 1, Left: 1, FirstHalf: 20_000, FirstNine: 30_000, Misses: []string{"answered"}}); !reflect.DeepEqual(did[0], want) {
		t.Errorf("against the goal: %+v\nwant              %+v", did[0], want)
	}
	if d := did[1]; d.Kind != "android_build" || d.Asked != 1 || len(d.Misses) > 0 {
		t.Errorf("Android against the goal: %+v", d)
	}
	alarms := 0
	if err := s.Goal().Look(ctx, time.Now(), func(_ context.Context, kind, _, text string) error {
		alarms++
		if kind != "builds_miss_their_goal" || !strings.Contains(text, "The builds for iPhones miss their goal.") {
			t.Errorf("the alarm: %s %s", kind, text)
		}
		return nil
	}); err != nil || alarms > 1 {
		t.Errorf("%d alarms, %v", alarms, err)
	}

	week, err := s.BuildHealth(ctx, 7*24*time.Hour)
	if err != nil || len(week) != 2 || week[0].Ordered != 12 || week[0].Succeeded != 3 {
		t.Fatalf("the week: %+v, %v", week, err)
	}
	is("half ran in the week", week[0].RunHalf, 500)
}
