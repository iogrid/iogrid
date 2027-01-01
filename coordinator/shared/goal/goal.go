// Package goal says what a service of ours has to reach and how it did, and tells the operators when it misses that.
//
// The services count for themselves, each where it already knows: this package has only what is the same for all.
package goal

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Goal is what one kind of thing that customers ask for has to reach. The alarm and the administrators' page both take it
// from one place of its service. The numbers are what we want, and nothing that was measured.
type Goal struct {
	Kind string `json:"kind"`
	// Answered: so many of 100 get what they asked for. Whoever went away before is not one of them.
	Answered int64 `json:"answered_percent"`
	// First and Whole: for nine of ten it begins, and is there, within so many milliseconds. 0: there is no such goal.
	First int64 `json:"first_ms,omitempty"`
	Whole int64 `json:"whole_ms,omitempty"`
}

// Did says how those of one kind ended in a time. Asked is all of them together, and the next six are the ways.
type Did struct {
	Kind     string `json:"kind"`
	Asked    int64  `json:"asked"`
	Answered int64  `json:"answered"`
	None     int64  `json:"none"`   // no computer was there
	Busy     int64  `json:"busy"`   // all of them were at work
	Broken   int64  `json:"broken"` // a computer or ioGrid failed
	Late     int64  `json:"late"`   // it took too long
	Left     int64  `json:"left"`   // the customer went away before the end
	// Of those that were answered, half took no longer than Half and nine of ten no longer than Nine, in milliseconds.
	// 0: nobody knows.
	FirstHalf int64 `json:"first_half_ms,omitempty"`
	FirstNine int64 `json:"first_nine_ms,omitempty"`
	WholeHalf int64 `json:"whole_half_ms,omitempty"`
	WholeNine int64 `json:"whole_nine_ms,omitempty"`
	// Misses names what is behind the goal: answered, first, whole.
	Misses []string `json:"misses"`
}

// Judge writes down what misses the goal of its kind.
func (d *Did) Judge(goals []Goal) {
	d.Misses = []string{}
	g := of(goals, d.Kind)
	if d.Answered*100 < (d.Asked-d.Left)*g.Answered {
		d.Misses = append(d.Misses, "answered")
	}
	if g.First > 0 && d.FirstNine > g.First {
		d.Misses = append(d.Misses, "first")
	}
	if g.Whole > 0 && d.WholeNine > g.Whole {
		d.Misses = append(d.Misses, "whole")
	}
}

func of(goals []Goal, kind string) Goal {
	if i := slices.IndexFunc(goals, func(g Goal) bool { return g.Kind == kind }); i >= 0 {
		return goals[i]
	}
	return Goal{Kind: kind}
}

const (
	lookEvery = 5 * time.Minute
	// Of fewer than enough a single one would miss a goal of 95 in 100. When nobody at all got anything, few are enough.
	enough, few = 20, 5
)

func (d Did) tells() bool {
	stayed := d.Asked - d.Left
	return len(d.Misses) > 0 && stayed >= few && (stayed >= enough || d.Answered == 0)
}

// Words are what the alarm of one kind says around its numbers.
type Words struct {
	Title      string // "The AI misses its goal for chat."
	Asked, Got string // "calls were made", "got their answer"
	Broken     string // why some got nothing; "a computer or ioGrid failed" when it is empty
	Late       string // the same; "it took too long"
	First      string // "Nine of ten " and this and " within 5 seconds"
	Whole      string
	Guide      string // where it stands what to do
}

// Service is what is looked at.
type Service struct {
	Alarm string // the kind of the alarm
	Goals []Goal
	Words map[string]Words // of each kind
	// Did is how each kind did since then, judged.
	Did func(ctx context.Context, since time.Time) ([]Did, error)
	// Today: so few ask in an hour that the whole day (UTC) is looked at too.
	Today bool
}

// Raise tells the operators, once for the same kind and reference.
type Raise func(ctx context.Context, kind, reference, text string) error

// Watch looks every five minutes until ctx ends. Every pod may do it: each kind has one alarm a day.
func (s Service) Watch(ctx context.Context, log *slog.Logger, raise Raise) {
	Every(ctx, lookEvery, log, "nobody hears whether a service misses its goal", func(ctx context.Context) error {
		return s.Look(ctx, time.Now(), raise)
	})
}

// Look raises an alarm for each kind that misses its goal at that time.
func (s Service) Look(ctx context.Context, now time.Time, raise Raise) error {
	// This hour alone would have hardly anything at its begin.
	times := []time.Time{now.UTC().Truncate(time.Hour).Add(-time.Hour)}
	if today := now.UTC().Truncate(24 * time.Hour); s.Today && today.Before(times[0]) {
		times = append(times, today)
	}
	told, errs := map[string]bool{}, []error{}
	for _, since := range times {
		all, err := s.Did(ctx, since)
		errs = append(errs, err)
		for _, d := range all {
			if told[d.Kind] || !d.tells() {
				continue
			}
			told[d.Kind] = true
			errs = append(errs, raise(ctx, s.Alarm, since.Format(time.DateOnly)+" "+d.Kind, d.words(of(s.Goals, d.Kind), s.Words[d.Kind], since)))
		}
	}
	return errors.Join(errs...)
}

// words are the alarm.
func (d Did) words(g Goal, w Words, since time.Time) string {
	said := []string{fmt.Sprintf("%s Since %s UTC %d %s, and %d %s; the goal is %d of 100.",
		w.Title, since.Format("15:04"), d.Asked, w.Asked, d.Answered, w.Got, g.Answered)}
	for _, no := range []struct {
		n   int64
		why string
	}{{d.None, "no computer was there"}, {d.Busy, "all computers were at work"},
		{d.Broken, cmp.Or(w.Broken, "a computer or ioGrid failed")}, {d.Late, cmp.Or(w.Late, "it took too long")}} {
		if no.n > 0 {
			said = append(said, fmt.Sprintf("%d got none because %s.", no.n, no.why))
		}
	}
	if d.Left > 0 {
		said = append(said, fmt.Sprintf("%d went away before the end and count for nothing.", d.Left))
	}
	for _, slow := range []struct {
		what       string
		nine, goal int64
	}{{w.First, d.FirstNine, g.First}, {w.Whole, d.WholeNine, g.Whole}} {
		if slow.goal > 0 && slow.nine > slow.goal {
			said = append(said, fmt.Sprintf("Nine of ten %s within %d seconds; the goal is %d.", slow.what, (slow.nine+999)/1000, slow.goal/1000))
		}
	}
	return strings.Join(said, " ") + " What to do: " + w.Guide + "."
}

// Every does something again and again until ctx ends, and writes down when it cannot.
func Every(ctx context.Context, wait time.Duration, log *slog.Logger, cannot string, do func(ctx context.Context) error) {
	again := time.NewTicker(wait)
	defer again.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-again.C:
		}
		once, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := do(once); err != nil && ctx.Err() == nil {
			log.Error(cannot, slog.String("error", err.Error()))
		}
		cancel()
	}
}

// Billing gives the alarms to billing-svc, which shows them to the operators and mails them.
func Billing(url, serviceToken string) Raise {
	client := &http.Client{Timeout: 10 * time.Second}
	return func(ctx context.Context, kind, reference, text string) error {
		body, err := json.Marshal(map[string]string{"kind": kind, "reference": reference, "text": text})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/v1/alarms", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+serviceToken)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("billing-svc answers %d to an alarm", resp.StatusCode)
		}
		return nil
	}
}
