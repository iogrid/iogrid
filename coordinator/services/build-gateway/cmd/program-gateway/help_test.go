package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestBuildHelp(t *testing.T) {
	const name = "PROGRAM_GATEWAY_SIGN_IN_HELP"
	p := parts{logger: slog.New(slog.DiscardHandler)}
	if mount, err := buildHelp(p, nil); err != nil || mount == nil {
		t.Errorf("off: %v", err)
	}
	t.Setenv(name, "on")
	if mount, err := buildHelp(p, noLines{}); err != nil || mount == nil {
		t.Errorf("on: %v", err)
	}
	if _, err := buildHelp(p, nil); err == nil || !strings.Contains(err.Error(), "PROGRAM_GATEWAY_LINE") {
		t.Errorf("without the line: %v", err)
	}
	t.Setenv(findTickets, "a word of its owner")
	// All speech and all lines of the computers run through this program: a slip here ends only this one thing.
	var log bytes.Buffer
	p.logger = slog.New(slog.NewJSONHandler(&log, nil))
	if mount, err := buildHelp(p, noLines{}); err != nil || mount == nil {
		t.Errorf("a wrong ticket: %v", err)
	}
	if said := log.String(); strings.Count(said, "\n") != 1 || !strings.Contains(said, `"level":"ERROR"`) || !strings.Contains(said, findTickets) || strings.Contains(said, "a word") {
		t.Errorf("a wrong ticket: %s", said)
	}
	log.Reset()
	t.Setenv(findTickets, strings.Repeat("0a", 32)+"=2,2027-01-05T04:40:00Z")
	if mount, err := buildHelp(p, noLines{}); err != nil || mount == nil {
		t.Errorf("with a ticket: %v", err)
	}
	if log.Len() != 0 {
		t.Errorf("with a ticket: %s", &log)
	}
	t.Setenv(name, "yes")
	if _, err := buildHelp(p, noLines{}); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("neither on nor off: %v", err)
	}
}
