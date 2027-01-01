package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/goal"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Goals is the only place of the goals: the alarm and the administrators' page both take them from here. Each time is one
// of steps. An answer that comes in one piece has no First.
var Goals = []goal.Goal{
	{Kind: string(Chat), Answered: 95, First: 5_000, Whole: 60_000},
	{Kind: string(Transcript), Answered: 95, Whole: 20_000},
	{Kind: string(Speech), Answered: 95, First: 3_000, Whole: 30_000},
}

// steps are the times that an answer is counted by, in milliseconds: it took no longer than this one, and longer than the
// one before. No call takes longer than the last one (call.within, and two attempts).
var steps = []int64{500, 1_000, 2_000, 3_000, 5_000, 10_000, 20_000, 30_000, 60_000, 120_000, 300_000, 600_000}

// How a call ended, as it stands in the table.
const (
	answered  = "answered"
	noneThere = "none"   // no computer with such a model was there
	allBusy   = "busy"   // all of them were at work
	itBroke   = "broken" // the computer went away or failed, or ioGrid did
	tooLate   = "late"   // it was stopped because it took too long
	hungUp    = "left"   // the customer went away before the end
)

const (
	talliesStay = 31 * 24 * time.Hour
	writeEvery  = 10 * time.Second
)

// Tally counts how the calls end and how long they take, in sums for each hour and kind. It knows no customer, no
// computer, no model and no word of anybody. A nil one counts nothing.
type Tally struct {
	pool *pgxpool.Pool
	mu   sync.Mutex
	news map[sum]int64 // what is not in the table yet
}

type sum struct {
	hour time.Time
	kind Kind
	what string
}

func NewTally(pool *pgxpool.Pool) *Tally { return &Tally{pool: pool, news: map[sum]int64{}} }

// EnsureSchema makes the table. Every pod may call it at any time.
func (t *Tally) EnsureSchema(ctx context.Context) error {
	_, err := t.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS ai_hours (
    hour  TIMESTAMPTZ NOT NULL,
    kind  TEXT NOT NULL,   -- chat, transcription, speech
    what  TEXT NOT NULL,   -- how a call ended; first_<ms> and whole_<ms>: an answer that took no longer than this
    calls BIGINT NOT NULL,
    PRIMARY KEY (hour, kind, what)
);`)
	if err != nil {
		return fmt.Errorf("ai: ensure schema: %w", err)
	}
	return nil
}

// count takes one call. first is 0 when its answer did not begin, or came in one piece.
func (t *Tally) count(kind Kind, how string, first, whole time.Duration) {
	if t == nil {
		return
	}
	what := []string{how}
	if how == answered {
		what = append(what, "whole_"+step(whole))
		if first > 0 {
			what = append(what, "first_"+step(first))
		}
	}
	hour := time.Now().UTC().Truncate(time.Hour)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, w := range what {
		t.news[sum{hour, kind, w}]++
	}
}

func step(took time.Duration) string {
	i, _ := slices.BinarySearch(steps, took.Milliseconds())
	return strconv.FormatInt(steps[min(i, len(steps)-1)], 10)
}

// refused takes a call that got a no. One that is wrong in itself, or that its customer cannot pay, is not counted:
// that says nothing about the service.
func (t *Tally) refused(kind Kind, no *failure) {
	switch no {
	case nobody:
		t.count(kind, noneThere, 0, 0)
	case full:
		t.count(kind, allBusy, 0, 0)
	case broken, noLedger:
		t.count(kind, itBroke, 0, 0)
	case late:
		t.count(kind, tooLate, 0, 0)
	}
}

// Write brings into the table what was counted since the last time. What cannot be written waits for the next time.
func (t *Tally) Write(ctx context.Context) error {
	t.mu.Lock()
	news := t.news
	t.news = map[sum]int64{}
	t.mu.Unlock()
	if len(news) == 0 {
		return nil
	}
	var hours []time.Time
	var kinds, whats []string
	var calls []int64
	for s, n := range news {
		hours, kinds, whats, calls = append(hours, s.hour), append(kinds, string(s.kind)), append(whats, s.what), append(calls, n)
	}
	ctx, cancel := context.WithTimeout(ctx, writeEvery)
	defer cancel()
	// In one order, so that two pods never wait for each other.
	_, err := t.pool.Exec(ctx, `
		INSERT INTO ai_hours (hour, kind, what, calls)
		SELECT * FROM unnest($1::timestamptz[], $2::text[], $3::text[], $4::bigint[]) AS n (hour, kind, what, calls) ORDER BY hour, kind, what
		ON CONFLICT (hour, kind, what) DO UPDATE SET calls = ai_hours.calls + excluded.calls`, hours, kinds, whats, calls)
	if err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		for s, n := range news {
			t.news[s] += n
		}
		return fmt.Errorf("the sums of the AI answers: %w", err)
	}
	return nil
}

// Keep writes the sums every ten seconds, and looks at them every five minutes, until ctx ends. The last Write is for
// whoever ends the program.
func (t *Tally) Keep(ctx context.Context, log *slog.Logger, raise goal.Raise) {
	go t.goal().Watch(ctx, log, raise)
	goal.Every(ctx, writeEvery, log, "the AI answers are not counted", t.Write)
}

// goal is what is looked at for the alarm. What is older than talliesStay goes with the same look.
func (t *Tally) goal() goal.Service {
	words := map[string]goal.Words{}
	for _, g := range Goals {
		words[g.Kind] = goal.Words{Title: "The AI misses its goal for " + g.Kind + ".", Asked: "calls were made", Got: "got their answer",
			First: "answers began", Whole: "answers were over", Guide: "docs/operator/ai-models.md"}
	}
	return goal.Service{Alarm: "ai_misses_its_goal", Goals: Goals, Words: words, Did: func(ctx context.Context, since time.Time) ([]goal.Did, error) {
		if _, err := t.pool.Exec(ctx, `DELETE FROM ai_hours WHERE hour < now() - $1::interval`, talliesStay); err != nil {
			return nil, err
		}
		all, err := t.read(ctx, since, "")
		var did []goal.Did
		for _, a := range slices.Concat(all...) {
			did = append(did, a.Did)
		}
		return did, err
	}}
}

// Answers says how the calls of one kind did in a time. Each time in it is rounded up to one of steps.
type Answers struct {
	goal.Did
	begin time.Time
}

// read returns the sums since then, for each hour or day of UTC that has any, or with "" for all of it in one.
func (t *Tally) read(ctx context.Context, since time.Time, by string) ([][]Answers, error) {
	rows, err := t.pool.Query(ctx, `
		SELECT CASE WHEN $2 = '' THEN $1 ELSE date_trunc($2, hour, 'UTC') END AS begin, kind, what, sum(calls)::bigint
		FROM ai_hours WHERE hour >= $1 GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, since, by)
	if err != nil {
		return nil, err
	}
	var all [][]Answers
	var begin time.Time
	var kind, what string
	var calls int64
	var took map[string]map[int64]int64 // first and whole: how many answers there are for each of steps
	last := func() *Answers { group := all[len(all)-1]; return &group[len(group)-1] }
	end := func() {
		if len(all) > 0 {
			last().finish(took)
		}
	}
	_, err = pgx.ForEachRow(rows, []any{&begin, &kind, &what, &calls}, func() error {
		switch {
		case len(all) == 0 || !last().begin.Equal(begin):
			end()
			all = append(all, nil)
		case last().Kind == kind:
			last().add(what, calls, took)
			return nil
		default:
			end()
		}
		group := &all[len(all)-1]
		*group = append(*group, Answers{Did: goal.Did{Kind: kind}, begin: begin.UTC()})
		took = map[string]map[int64]int64{"first": {}, "whole": {}}
		last().add(what, calls, took)
		return nil
	})
	if err != nil {
		return nil, err
	}
	end()
	return all, nil
}

func (a *Answers) add(what string, calls int64, took map[string]map[int64]int64) {
	if part, ms, ok := strings.Cut(what, "_"); ok {
		if n, err := strconv.ParseInt(ms, 10, 64); err == nil && took[part] != nil {
			took[part][n] += calls
		}
		return
	}
	into := map[string]*int64{answered: &a.Answered, noneThere: &a.None, allBusy: &a.Busy, itBroke: &a.Broken, tooLate: &a.Late, hungUp: &a.Left}[what]
	if into == nil { // of a newer version than this pod
		return
	}
	*into += calls
	a.Asked += calls
}

func (a *Answers) finish(took map[string]map[int64]int64) {
	a.FirstHalf, a.FirstNine = noLonger(took["first"], 50), noLonger(took["first"], 90)
	a.WholeHalf, a.WholeNine = noLonger(took["whole"], 50), noLonger(took["whole"], 90)
	a.Judge(Goals)
}

// noLonger is the time that so many of 100 answers did not need more than.
func noLonger(took map[int64]int64, percent int64) int64 {
	var all, so int64
	for _, n := range took {
		all += n
	}
	for _, ms := range steps {
		if so += took[ms]; so > 0 && so*100 >= all*percent {
			return ms
		}
	}
	return 0
}

// Span is what one hour, one day, or the last so many hours had. A time without a call is not there.
type Span struct {
	Begin time.Time `json:"begin"`
	Hours int       `json:"hours"`
	Kinds []Answers `json:"kinds"`
}

// Health is GET /internal/v1/ai/health, for the administrators: the goals, the last 24 hours and 7 days, and each of the
// last 24 hours and 30 days by itself. Only sums, of nobody. token is what a service of ours shows.
func (t *Tally) Health(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, token) {
			svcauth.Refuse(w, token)
			return
		}
		hour := time.Now().UTC().Truncate(time.Hour)
		today := hour.Truncate(24 * time.Hour)
		out := struct {
			Goals []goal.Goal `json:"goals"`
			Spans []Span      `json:"spans"`
			Hours []Span      `json:"hours"`
			Days  []Span      `json:"days"`
		}{Goals: Goals, Hours: []Span{}, Days: []Span{}}
		var errs []error
		read := func(since time.Time, by string, hours int) []Span {
			all, err := t.read(r.Context(), since, by)
			errs = append(errs, err)
			spans := []Span{}
			for _, kinds := range all {
				spans = append(spans, Span{Begin: kinds[0].begin, Hours: hours, Kinds: kinds})
			}
			return spans
		}
		for _, hours := range []int{24, 168} {
			begin := hour.Add(-time.Duration(hours-1) * time.Hour)
			span := Span{Begin: begin, Hours: hours, Kinds: []Answers{}}
			if got := read(begin, "", hours); len(got) > 0 {
				span = got[0]
			}
			out.Spans = append(out.Spans, span)
		}
		out.Hours, out.Days = read(hour.Add(-23*time.Hour), "hour", 1), read(today.AddDate(0, 0, -29), "day", 24)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := errors.Join(errs...); err != nil {
			a := fault.New(r, fmt.Errorf("the sums of the AI answers: %w", err), fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}
}
