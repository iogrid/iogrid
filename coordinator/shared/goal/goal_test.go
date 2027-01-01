package goal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var goals = []Goal{{Kind: "build", Answered: 95, First: 600_000}}

func did(d Did) Did { d.Kind = "build"; d.Judge(goals); return d }

func TestWhatMissesTheGoal(t *testing.T) {
	for want, d := range map[string]Did{
		"[]":               {Asked: 100, Answered: 95, None: 5, FirstNine: 600_000},
		"[answered]":       {Asked: 100, Answered: 94, None: 6},
		"[first]":          {Asked: 1, Answered: 1, FirstNine: 600_001},
		"[answered first]": {Asked: 3, Answered: 1, Left: 1, Broken: 1, FirstNine: 700_000},
	} {
		if got := fmt.Sprint(did(d).Misses); got != want {
			t.Errorf("%+v misses %s, want %s", d, got, want)
		}
	}
	if d := did(Did{Asked: 9, Left: 9}); len(d.Misses) > 0 || d.Misses == nil {
		t.Errorf("they all went away: %+v", d)
	}
	other := Did{Kind: "of a newer version", Asked: 5}
	if other.Judge(goals); len(other.Misses) > 0 {
		t.Errorf("a kind without a goal misses it: %+v", other)
	}
}

func TestWhenTheOperatorsHearOfIt(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 20, 0, 0, time.UTC)
	type alarm struct{ kind, reference, text string }
	look := func(now time.Time, today bool, by map[string]Did) (all []alarm) {
		t.Helper()
		s := Service{Alarm: "builds_miss_their_goal", Goals: goals, Today: today,
			Words: map[string]Words{"build": {Title: "The builds miss their goal.", Asked: "were ordered", Got: "went well", First: "began", Guide: "there"}},
			Did: func(_ context.Context, since time.Time) ([]Did, error) {
				d, ok := by[since.Format("02 15:04")]
				if !ok {
					return nil, nil
				}
				return []Did{did(d)}, nil
			}}
		if err := s.Look(t.Context(), now, func(_ context.Context, kind, reference, text string) error {
			all = append(all, alarm{kind, reference, text})
			return nil
		}); err != nil {
			t.Error(err)
		}
		return all
	}
	few, bad := Did{Asked: 4, None: 4}, Did{Asked: 24, Answered: 20, Broken: 2, None: 1, Left: 1, FirstNine: 900_100}

	if got := look(now, true, map[string]Did{"31 14:00": few, "31 00:00": few}); len(got) > 0 {
		t.Errorf("of four: %+v", got)
	}
	if got := look(now, true, map[string]Did{"31 14:00": {Asked: 6, Left: 1, Late: 5}}); len(got) != 1 {
		t.Errorf("five, and nobody got anything: %+v", got)
	}
	if got := look(now, false, map[string]Did{"31 00:00": bad}); len(got) > 0 {
		t.Errorf("the day of whom only the hours count: %+v", got)
	}
	got := look(now, true, map[string]Did{"31 14:00": few, "31 00:00": bad})
	want := alarm{"builds_miss_their_goal", "2026-12-31 build", "The builds miss their goal. Since 00:00 UTC 24 were ordered, and 20 went well; the goal is 95 of 100. " +
		"1 got none because no computer was there. 2 got none because a computer or ioGrid failed. 1 went away before the end and count for nothing. " +
		"Nine of ten began within 901 seconds; the goal is 600. What to do: there."}
	if len(got) != 1 || got[0] != want {
		t.Errorf("the day: %+v\nwant     %+v", got, want)
	}
	// Both times are bad, and it is one alarm.
	if got := look(now, true, map[string]Did{"31 14:00": bad, "31 00:00": bad}); len(got) != 1 || !strings.Contains(got[0].text, "Since 14:00") {
		t.Errorf("twice: %+v", got)
	}
	// Right after midnight the hours are those of yesterday, and the day is one with them.
	if got := look(now.Add(9*time.Hour), true, map[string]Did{"31 23:00": bad, "01 00:00": bad}); len(got) != 1 || got[0].reference != "2026-12-31 build" {
		t.Errorf("after midnight: %+v", got)
	}
}

func TestAServiceThatCannotSayHowItDid(t *testing.T) {
	broken := errors.New("no database")
	s := Service{Goals: goals, Did: func(context.Context, time.Time) ([]Did, error) { return nil, broken }}
	if err := s.Look(t.Context(), time.Now(), nil); !errors.Is(err, broken) {
		t.Error(err)
	}
}

func TestBillingHearsOfIt(t *testing.T) {
	status := http.StatusOK
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/alarms" || r.Header.Get("Authorization") != "Bearer token" ||
			string(body) != `{"kind":"k","reference":"r","text":"t"}` {
			t.Errorf("%s %s %s", r.Method, r.URL.Path, body)
		}
		w.WriteHeader(status)
	}))
	defer billing.Close()
	raise := Billing(billing.URL, "token")
	if err := raise(t.Context(), "k", "r", "t"); err != nil {
		t.Error(err)
	}
	status = http.StatusBadGateway
	if err := raise(t.Context(), "k", "r", "t"); err == nil {
		t.Error("an alarm that nobody took is no error")
	}
}
