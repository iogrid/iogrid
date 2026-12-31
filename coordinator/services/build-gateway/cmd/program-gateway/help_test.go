package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/signinhelp"
)

func TestBuildHelp(t *testing.T) {
	const name = "PROGRAM_GATEWAY_SIGN_IN_HELP"
	p := parts{logger: slog.New(slog.DiscardHandler)}
	if mount, err := buildHelp(p, nil, signinhelp.Passes{}); err != nil || mount == nil {
		t.Errorf("off: %v", err)
	}
	t.Setenv(name, "on")
	if mount, err := buildHelp(p, noLines{}, signinhelp.Passes{}); err != nil || mount == nil {
		t.Errorf("on: %v", err)
	}
	if _, err := buildHelp(p, nil, signinhelp.Passes{}); err == nil || !strings.Contains(err.Error(), "PROGRAM_GATEWAY_LINE") {
		t.Errorf("without the line: %v", err)
	}
	t.Setenv(findTickets, "a word of its owner")
	// All speech and all lines of the computers run through this program: a slip here ends only this one thing.
	var log bytes.Buffer
	p.logger = slog.New(slog.NewJSONHandler(&log, nil))
	if mount, err := buildHelp(p, noLines{}, signinhelp.Passes{}); err != nil || mount == nil {
		t.Errorf("a wrong ticket: %v", err)
	}
	if said := log.String(); strings.Count(said, "\n") != 1 || !strings.Contains(said, `"level":"ERROR"`) || !strings.Contains(said, findTickets) || strings.Contains(said, "a word") {
		t.Errorf("a wrong ticket: %s", said)
	}
	log.Reset()
	t.Setenv(findTickets, strings.Repeat("0a", 32)+"=2,2027-01-05T04:40:00Z")
	if mount, err := buildHelp(p, noLines{}, signinhelp.Passes{}); err != nil || mount == nil {
		t.Errorf("with a ticket: %v", err)
	}
	if log.Len() != 0 {
		t.Errorf("with a ticket: %s", &log)
	}
	t.Setenv(name, "yes")
	if _, err := buildHelp(p, noLines{}, signinhelp.Passes{}); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("neither on nor off: %v", err)
	}
}

func TestReadPasses(t *testing.T) {
	const key = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE"
	for _, c := range []struct {
		keys, seats   string
		want, newSeat int
		wrong         string // the setting that the log names
	}{
		{"", "", 0, 100, ""},
		{key, "", 1, 100, ""},
		{key, "250", 1, 250, ""},
		{key[1:], "", 0, 100, findPassKeys},
		// Nothing but zeros, and one of our tests: other people can sign with both.
		{strings.Repeat("A", 43), "", 0, 100, findPassKeys},
		{key + " 6kpsY-KcUgq-9VB7Ey7F-ZVHdq6-vnuSQh7qaRRG0iw", "", 0, 100, findPassKeys},
		// The number is what holds, so without it no pass is taken.
		{key, "many", 0, 0, findSeatsADay},
	} {
		t.Setenv(findPassKeys, c.keys)
		t.Setenv(findSeatsADay, c.seats)
		var log bytes.Buffer
		got := readPasses(slog.New(slog.NewJSONHandler(&log, nil)))
		if len(got.Keys) != c.want || got.NewSeats != c.newSeat {
			t.Errorf("%q, %q: %d keys, %d new seats", c.keys, c.seats, len(got.Keys), got.NewSeats)
		}
		said := log.String()
		if c.wrong == "" && said != "" {
			t.Errorf("%q, %q: %s", c.keys, c.seats, said)
		}
		if c.wrong != "" && (strings.Count(said, "\n") != 1 || !strings.Contains(said, `"level":"ERROR"`) || !strings.Contains(said, c.wrong) || strings.Contains(said, key[1:]) || strings.Contains(said, "AAAA") || strings.Contains(said, "6kps") || strings.Contains(said, "many")) {
			t.Errorf("%q, %q: %s", c.keys, c.seats, said)
		}
	}
}
