package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// waitsFor waits for what does not come at once.
func waitsFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within 10 s: %s", what)
		}
	}
}

// The iPhone has his time zone when it starts, and a new one while it runs.
func TestZone(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.send(`{"t":"zone","name":"Asia/Tokyo"}`, `{"t":"zone","name":"Asia/Muscat"}`)
	w.has("xcrun simctl boot")
	w.send(`{"t":"zone","name":"../../../../etc/passwd"}`, `{"t":"zone","name":"Europe/Berlin"}`)
	var set []string
	waitsFor(t, "the new one", func() bool {
		set = nil
		for _, call := range w.calls() {
			if _, what, is := strings.Cut(call, "sudo -n /bin/ln -sfn "); is {
				set = append(set, what)
			} else if strings.Contains(call, "simctl boot ") {
				set = append(set, "boot")
			}
		}
		return len(set) > 0 && strings.Contains(set[len(set)-1], "Berlin")
	})
	const files, of = "/var/db/timezone/zoneinfo/", " /etc/localtime"
	if want := []string{files + "Asia/Muscat" + of, "boot", files + "Europe/Berlin" + of}; !slices.Equal(set, want) {
		t.Errorf("the machine has got %q", set)
	}
	_ = w.end()
	for _, place := range []string{"Asia", "Berlin", "passwd"} {
		if strings.Contains(w.log.String(), place) {
			t.Errorf("where he is stands in the log: %s", place)
		}
	}
}

// What browsers say is there, whatever this machine has under its zone files, and nothing else is.
func TestKnows(t *testing.T) {
	for _, name := range []string{"Asia/Calcutta", "Asia/Katmandu", "Asia/Rangoon", "Asia/Saigon", "Europe/Kiev", "America/Buenos_Aires", "America/Argentina/Buenos_Aires", "Etc/GMT-4", "UTC"} {
		if err := knows(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "Local", "Asia", "Asia/Nowhere", "../../../etc/localtime", "/etc/localtime", "Asia/../Asia/Tokyo", "zone.tab", "-h", "UTC;id", "UTC\x00"} {
		if knows(name) == nil {
			t.Errorf("%q is no time zone", name)
		}
	}
}

// Of many that come while the phone starts the last one counts, and nobody waits.
func TestZoned(t *testing.T) {
	d := newDemo(settings{})
	var has []string
	set := func(_ context.Context, name string) error { has = append(has, name); return nil }
	d.hasTime(t.Context(), set)
	for range 100 {
		d.zoned("Asia/Tokyo")
		d.zoned("Asia/Muscat")
	}
	d.hasTime(t.Context(), set)
	d.hasTime(t.Context(), set)
	if len(has) != 1 || has[0] != "Asia/Muscat" {
		t.Errorf("the phone gets %v", has)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	d.zoned("UTC")
	d.followsTime(ctx, func(context.Context, string) error { return errors.New("not today") }) // and it returns
}
