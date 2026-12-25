package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// onMac skips where no Mac is.
func onMac(t *testing.T) {
	if os.Getenv("TRY_ON_MAC") == "" {
		t.Skip("TRY_ON_MAC is empty: this needs a Mac")
	}
	must(t, os.Setenv("LC_ALL", "en_US.UTF-8"))
}

const ours = "work/ours"

// TestCompileOnMac makes our programs with the product's own call: compiled and linked, with its flags. What came out is
// looked at too.
func TestCompileOnMac(t *testing.T) {
	onMac(t)
	must(t, errors.Join(os.RemoveAll(ours), os.MkdirAll(ours, 0o755)))
	for _, s := range sources {
		from := time.Now()
		if err := s.compile(t.Context(), "demo", ours, "build"); err != nil {
			t.Error(err)
			continue
		}
		program := filepath.Join(ours, s.program)
		_, signed, err := runAll(t.Context(), time.Minute, "", "codesign", "-dv", program)
		archs, err2 := run(t.Context(), time.Minute, "", "lipo", "-archs", program)
		if err := errors.Join(err, err2); err != nil {
			t.Errorf("%s: %v", s.program, err)
		}
		t.Logf("%s: %.1f s, %s, %s", s.program, time.Since(from).Seconds(), strings.TrimSpace(archs), strings.Join(strings.Fields(signed), " "))
	}
}

// TestCoverOnMac covers the programs of the phone as the product does, before any phone runs.
func TestCoverOnMac(t *testing.T) {
	onMac(t)
	p, from := &phone{}, time.Now()
	must(t, p.find(t.Context()))
	t.Logf("%d folders read: %.1f s", len(p.others), time.Since(from).Seconds())
	must(t, os.WriteFile("build/closed-before.txt", list(p), 0o644))
	var names strings.Builder
	for _, o := range p.others {
		if o.info != nil {
			continue
		}
		entries, err := os.ReadDir(o.folder)
		must(t, err)
		fmt.Fprint(&names, filepath.Base(o.folder), ":")
		for _, e := range entries {
			if filepath.Ext(e.Name()) != ".lproj" {
				fmt.Fprint(&names, " ", e.Name())
			}
		}
		fmt.Fprintln(&names)
	}
	must(t, os.WriteFile("build/only-names.txt", []byte(names.String()), 0o644))
	sign, err := os.ReadFile(filepath.Join(ours, "sign"))
	must(t, err)
	from = time.Now()
	must(t, cover(t.Context(), p.others, sign, "/dev/null"))
	must(t, p.stillClosed())
	covered := 0
	for _, o := range p.others {
		if o.there != nil {
			covered++
		}
	}
	mounts, err := run(t.Context(), time.Minute, "", "mount")
	must(t, err)
	must(t, os.WriteFile("build/mounts-of-the-covers.txt", []byte(mounts), 0o644))
	if n := strings.Count(mounts, "tmpfs on "); n < covered || covered < 3 {
		t.Errorf("%d covered, and macOS names %d", covered, n)
	}
	t.Logf("%d of %d programs covered: %.1f s", covered, len(p.others), time.Since(from).Seconds())
}

// TestOnMac does on a real Mac what needs no screen program: the start of the phone, twice, the app
// and its keychain, the clipboard. try.sh runs it when a visitor could not get the phone.
func TestOnMac(t *testing.T) {
	onMac(t)
	zip := os.Getenv("TRY_APP")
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
	step("find the phone", func() error { return p.find(ctx) })
	for _, start := range []string{"first", "second"} {
		step(start+" start of the phone", func() error { return errors.Join(p.begin(ctx), p.ready(ctx)) })
		if start == "first" {
			step("install", func() error { return p.install(ctx, 5*time.Minute) })
		}
		step("launch", func() error {
			pid, err := p.launch(ctx)
			if err == nil && !alive(pid) {
				t.Errorf("the app does not run: %d", pid)
			}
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
			p.runs = false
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
