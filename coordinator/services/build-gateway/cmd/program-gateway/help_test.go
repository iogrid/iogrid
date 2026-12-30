package main

import (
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
	if _, err := buildHelp(p, noLines{}); err == nil || !strings.Contains(err.Error(), findTickets) || strings.Contains(err.Error(), "a word") {
		t.Errorf("no ticket: %v", err)
	}
	t.Setenv(findTickets, strings.Repeat("0a", 32)+"=2,2027-01-05T04:40:00Z")
	if mount, err := buildHelp(p, noLines{}); err != nil || mount == nil {
		t.Errorf("with a ticket: %v", err)
	}
	t.Setenv(name, "yes")
	if _, err := buildHelp(p, noLines{}); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("neither on nor off: %v", err)
	}
}
