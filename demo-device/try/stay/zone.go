package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// SHORT=zone: the phone shows the time of its visitor. The app says its time zone when it starts, and each time that the phone tells it of another one.
// Two openings, because the second one begins with the data of the first, and with a visitor who is somewhere else.

// zones is what the app has said about it since it was opened.
func (v *visit) zones() (all []string) {
	for line := range strings.Lines(v.says()) {
		if _, zone, is := strings.Cut(strings.TrimSpace(line), "zone "); is && !strings.Contains(line, "found ") {
			all = append(all, zone)
		}
	}
	return all
}

func (v *visit) saysZone(name string) { v.send(fmt.Sprintf(`{"t":"zone","name":%q}`, name)) }

// hasZone waits for the last word of the app.
func (v *visit) hasZone(what string, one ...string) {
	from := time.Now()
	for !slices.Contains(one, v.lastZone()) && time.Since(from) < 15*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
	v.verdict(slices.Contains(one, v.lastZone()), "%s: after %.1f s the app has %v", what, time.Since(from).Seconds(), v.zones())
}

func (v *visit) lastZone() string {
	if all := v.zones(); len(all) > 0 {
		return all[len(all)-1]
	}
	return "none"
}

func (t *trial) zone(app string) error {
	shot := func(name string) {
		if p, ok := t.phone.(ofOwner); ok {
			p.shot(name)
		}
	}
	for i, first := range []string{"Asia/Muscat", "Europe/Berlin"} {
		fmt.Printf("--- opening %d: a visitor in %s\n", i+1, first)
		t.anew() // each opening has a machine that is new
		v, err := t.open(app)
		if err != nil {
			return err
		}
		v.saysZone(first) // as the relay does it: at once, long before the phone starts
		if err := v.ready(); err != nil {
			return err
		}
		v.hasZone("at its start", first)
		t.verdict(len(v.zones()) == 1, "and it has had no other one before: %v", v.zones())
		shot("begins-in-" + strings.ReplaceAll(first, "/", "-"))
		v.saysZone("Nowhere/City")
		v.saysZone("../../../etc/localtime")
		time.Sleep(3 * time.Second)
		t.verdict(v.lastZone() == first, "what is no time zone changes nothing: %v", v.zones())
		v.saysZone("Asia/Calcutta") // an old name, which browsers still say
		v.hasZone("another one while the phone runs", "Asia/Calcutta", "Asia/Kolkata")
		time.Sleep(3 * time.Second) // for the clock at the top
		shot("goes-to-Calcutta")
		v.has = i // the touch of the first opening is in its data
		v.tap(1)
		t.verdict(v.close() == nil, "the phone is saved")
	}
	return nil
}
