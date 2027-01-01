//go:build integration

package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

func newTally(t *testing.T) *Tally {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tally := NewTally(pool)
	for range 2 {
		if err := tally.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	tally.has(t, `TRUNCATE ai_hours`)
	return tally
}

func (t *Tally) has(tt *testing.T, sql string, args ...any) {
	tt.Helper()
	if _, err := t.pool.Exec(tt.Context(), sql, args...); err != nil {
		tt.Fatal(err)
	}
}

// went puts calls that ended so into the hour that is so many hours ago.
func (t *Tally) went(tt *testing.T, hoursAgo int, kind Kind, what string, calls int) {
	tt.Helper()
	t.has(tt, `INSERT INTO ai_hours VALUES ($1, $2, $3, $4) ON CONFLICT (hour, kind, what) DO UPDATE SET calls = excluded.calls`,
		time.Now().UTC().Truncate(time.Hour).Add(-time.Duration(hoursAgo)*time.Hour), string(kind), what, calls)
}

func TestTheSumsOfTwoPods(t *testing.T) {
	one := newTally(t)
	two := NewTally(one.pool)
	for range 3 {
		one.count(Chat, answered, 300*time.Millisecond, 1500*time.Millisecond)
		two.count(Chat, answered, 0, 9*time.Second)
	}
	two.count(Chat, hungUp, time.Second, time.Second)
	two.refused(Speech, full)

	// What cannot be written is not lost.
	dead, cancel := context.WithCancel(t.Context())
	cancel()
	if err := two.Write(dead); err == nil {
		t.Error("written without a database")
	}
	for _, tally := range []*Tally{one, two, two} {
		if err := tally.Write(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	all, err := one.read(t.Context(), time.Now().Add(-2*time.Hour), "")
	if err != nil || len(all) != 1 || len(all[0]) != 2 {
		t.Fatalf("%+v, %v", all, err)
	}
	chat, speech := all[0][0], all[0][1]
	want := Answers{Did: goal.Did{Kind: "chat", Asked: 7, Answered: 6, Left: 1, FirstHalf: 500, FirstNine: 500, WholeHalf: 2000, WholeNine: 10_000, Misses: []string{}}, begin: chat.begin}
	if !reflect.DeepEqual(chat, want) {
		t.Errorf("chat: %+v\nwant  %+v", chat, want)
	}
	if speech.Asked != 1 || speech.Busy != 1 || fmt.Sprint(speech.Misses) != "[answered]" {
		t.Errorf("speech: %+v", speech)
	}
}

func TestWhatTheAdministratorsRead(t *testing.T) {
	tally := newTally(t)
	ask := func() (status int, got struct {
		Goals []goal.Goal
		Spans []Span
		Hours []Span
		Days  []Span
	}) {
		t.Helper()
		w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/internal/v1/ai/health", nil)
		r.Header.Set("Authorization", "Bearer t")
		tally.Health("t")(w, r)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
		return w.Code, got
	}
	if status, got := ask(); status != http.StatusOK || len(got.Goals) != len(Goals) || len(got.Spans) != 2 || got.Spans[1].Hours != 168 ||
		got.Spans[0].Kinds == nil || got.Hours == nil || got.Days == nil || len(got.Hours)+len(got.Days) != 0 {
		t.Errorf("before the first call: %d %+v", status, got)
	}

	tally.went(t, 0, Chat, answered, 9)
	tally.went(t, 0, Chat, "whole_1000", 9)
	tally.went(t, 23, Chat, answered, 1)
	tally.went(t, 23, Chat, "whole_120000", 1)
	tally.went(t, 24, Chat, itBroke, 4)
	tally.went(t, 167, Transcript, noneThere, 5)
	tally.went(t, 168, Transcript, noneThere, 100)
	status, got := ask()
	if status != http.StatusOK || len(got.Spans) != 2 || len(got.Hours) != 2 {
		t.Fatalf("%d %+v", status, got)
	}
	day, week := got.Spans[0].Kinds, got.Spans[1].Kinds
	if len(day) != 1 || day[0].Asked != 10 || day[0].WholeNine != 1000 || len(day[0].Misses) != 0 {
		t.Errorf("a day: %+v", day)
	}
	if len(week) != 2 || week[0].Asked != 14 || week[0].Broken != 4 || fmt.Sprint(week[0].Misses) != "[answered]" || week[1].None != 5 {
		t.Errorf("a week: %+v", week)
	}
	var calls int64
	for i, d := range got.Days {
		if d.Hours != 24 || !d.Begin.Equal(d.Begin.Truncate(24*time.Hour)) || i > 0 && !d.Begin.After(got.Days[i-1].Begin) {
			t.Errorf("a day of its own: %+v", d)
		}
		for _, k := range d.Kinds {
			calls += k.Asked
		}
	}
	if calls != 119 {
		t.Errorf("the days have %d calls", calls)
	}
}

func TestTheGoalIsMissed(t *testing.T) {
	tally := newTally(t)
	type alarm struct{ kind, reference, text string }
	var all []alarm
	look := func(when string, want int) {
		t.Helper()
		all = nil
		raise := func(_ context.Context, kind, reference, text string) error {
			all = append(all, alarm{kind, reference, text})
			return errors.New("billing-svc is silent")
		}
		if err := tally.goal().Look(t.Context(), time.Now(), raise); (err != nil) != (want > 0) || len(all) != want {
			t.Errorf("%s: %d alarms, %v, want %d", when, len(all), err, want)
		}
	}
	look("nothing was asked", 0)
	tally.went(t, 0, Chat, answered, 17)
	tally.went(t, 1, Chat, itBroke, 2)
	look("two of 19", 0)
	tally.went(t, 0, Chat, answered, 38)
	look("just the goal", 0)
	tally.went(t, 1, Chat, itBroke, 3)
	look("three of 41", 1)
	if len(all) == 1 {
		day, kind, _ := strings.Cut(all[0].reference, " ")
		if _, err := time.Parse(time.DateOnly, day); err != nil || kind != "chat" || all[0].kind != "ai_misses_its_goal" ||
			!strings.Contains(all[0].text, "41 calls were made, and 38 got their answer; the goal is 95 of 100. 3 got none because a computer or ioGrid failed.") {
			t.Errorf("the alarm: %+v", all[0])
		}
	}
	tally.went(t, 2, Transcript, noneThere, 40)
	look("longer ago does not count", 1)
	tally.went(t, 0, Transcript, noneThere, 4)
	look("four that nobody answered", 1)
	tally.went(t, 0, Transcript, noneThere, 5)
	look("five that nobody answered", 2)
	tally.has(t, `TRUNCATE ai_hours`)
	tally.went(t, 0, Speech, hungUp, 90)
	look("they all went away", 0)
	tally.went(t, 0, Speech, answered, 20)
	tally.went(t, 0, Speech, "first_3000", 17)
	tally.went(t, 0, Speech, "first_10000", 3)
	tally.went(t, 0, Speech, "whole_30000", 20)
	look("too slow", 1)
	if len(all) == 1 && !strings.Contains(all[0].text, "Nine of ten answers began within 10 seconds; the goal is 3.") {
		t.Errorf("the alarm: %+v", all[0])
	}

	// A month later it is gone.
	tally.went(t, 31*24+1, Chat, answered, 1)
	tally.went(t, 30*24, Chat, answered, 1)
	_ = tally.goal().Look(t.Context(), time.Now(), func(context.Context, string, string, string) error { return nil })
	var left int
	if err := tally.pool.QueryRow(t.Context(), `SELECT count(*) FROM ai_hours WHERE kind = 'chat'`).Scan(&left); err != nil || left != 1 {
		t.Errorf("%d hours are left, %v", left, err)
	}
}

// Keep ends with its program.
func TestKeepEnds(t *testing.T) {
	tally := newTally(t)
	ctx, stop := context.WithCancel(t.Context())
	var log bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		tally.Keep(ctx, slog.New(slog.NewTextHandler(&log, nil)), nil)
	}()
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it goes on")
	}
	if log.Len() > 0 {
		t.Error(log.String())
	}
}
