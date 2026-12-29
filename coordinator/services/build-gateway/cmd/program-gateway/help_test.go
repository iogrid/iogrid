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
	t.Setenv(name, "yes")
	if _, err := buildHelp(p, noLines{}); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("neither on nor off: %v", err)
	}
}
