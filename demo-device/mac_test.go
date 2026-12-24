package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOnMac does on a real Mac what needs no screen program: the start of the phone, twice, the app
// and its keychain, the rest, the clipboard. try.sh runs it when a visitor could not get the phone.
func TestOnMac(t *testing.T) {
	zip := os.Getenv("TRY_APP")
	if zip == "" {
		t.Skip("TRY_APP names no app: this needs a Mac")
	}
	must(t, os.Setenv("LC_ALL", "en_US.UTF-8"))
	ctx := context.Background()
	step := func(name string, do func() error) {
		from := time.Now()
		if err := do(); err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		t.Logf("%s: %.1f s", name, time.Since(from).Seconds())
	}
	p := &phone{}
	step("unpack the app, rights and signature", func() error { return p.unpack(ctx, zip, filepath.Join(t.TempDir(), "app")) })
	step("shared cache", func() error { return makeCache(ctx) })
	for _, start := range []string{"first", "second"} {
		step(start+" start of the phone", func() error { return p.start(ctx) })
		step("keyboard", func() error { return p.newKeyboard(ctx) })
		if start == "first" {
			step("install", func() error { return p.install(ctx) })
		}
		step("launch", func() error {
			pid, err := p.launch(ctx)
			if err == nil && (!alive(pid) || p.find(ctx) != pid) {
				t.Errorf("the app does not run, or is not found: %d, %d", pid, p.find(ctx))
			}
			return err
		})
		step("rest", func() error {
			quiet, err := calm(ctx, 4*time.Minute)
			t.Logf("quiet: %v", quiet)
			return err
		})
		step("shut down", func() error {
			_, err := simctl(ctx, time.Minute, "io", p.udid, "screenshot", "build/phone-"+start+".png")
			if err != nil {
				t.Error(err)
			}
			if start == "first" {
				p.asks(t)
			}
			_, err = simctl(ctx, 2*time.Minute, "shutdown", p.udid)
			return err
		})
	}
}

// asks looks what the app has heard from its keychain, and reads the clipboard back.
func (p *phone) asks(t *testing.T) {
	ctx := t.Context()
	folder, err := simctl(ctx, time.Minute, "get_app_container", p.udid, p.bundle, "data")
	must(t, err)
	heard, err := os.ReadFile(filepath.Join(strings.TrimSpace(folder), "Documents", "heard.jsonl"))
	must(t, err)
	for line := range bytes.Lines(heard) {
		if bytes.Contains(line, []byte(`"keychain"`)) {
			t.Logf("keychain: %s", bytes.TrimSpace(line))
		}
	}
	const text = "Grüße مرحبا 👋 \"it's\" --"
	must(t, p.paste(ctx, text))
	if back, err := simctl(ctx, time.Minute, "pbpaste", p.udid); err != nil || back != text {
		t.Errorf("the clipboard has %q: %v", back, err)
	}
}
