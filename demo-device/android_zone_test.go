//go:build linux

package main

import (
	"strings"
	"testing"
)

// The phone has his time zone before he sees it, and a new one while it runs. What is no time zone does not get to it.
func TestAndroidZone(t *testing.T) {
	w := newGreen(t, theApp)
	w.connected()
	w.send(`{"t":"codec","want":"jpeg"}`, `{"t":"zone","name":"Asia/Tokyo"}`, `{"t":"zone","name":"Asia/Calcutta"}`)
	w.until("a picture", isJPEG)
	if is := w.phone.Asks("zone"); is != "Asia/Calcutta " {
		t.Errorf("before the first picture the phone has %q", is)
	}
	for i, none := range []string{"Asia/Nowhere", "", "Local", "../../etc/passwd", "UTC'; id; '", "$(id)", "-h", "Asia"} {
		w.send(`{"t":"zone","name":"` + none + `"}`)
		waitsFor(t, "it is refused: "+none, func() bool { return strings.Count(w.log.String(), "there is no such time zone") == i+1 })
	}
	// The page says it again with each connection. It is nothing new, so what he has set in the phone meanwhile stays.
	w.send(`{"t":"zone","name":"Asia/Muscat"}`)
	waitsFor(t, "the new one", func() bool { return strings.HasSuffix(w.phone.Asks("zone"), "Asia/Muscat ") })
	w.send(`{"t":"zone","name":"Asia/Muscat"}`, `{"t":"zone","name":"Europe/Berlin"}`)
	waitsFor(t, "the last one", func() bool { return strings.HasSuffix(w.phone.Asks("zone"), "Europe/Berlin ") })
	if is := w.phone.Asks("zone"); is != "Asia/Calcutta Asia/Muscat Europe/Berlin " {
		t.Errorf("the phone has got %q", is)
	}
	if err := w.end(); err != nil {
		t.Errorf("the end: %v", err)
	}
	for _, place := range []string{"Asia", "Berlin", "Calcutta"} {
		if strings.Contains(w.log.String(), place) {
			t.Errorf("where he is stands in the log: %s", place)
		}
	}
}

// A page from before says none, and a phone that does not take it is as good as one.
func TestAndroidZone_None(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("a picture", isJPEG)
	if is := w.phone.Asks("zone"); is != "" {
		t.Errorf("nobody has said a time zone, and the phone has got %q", is)
	}
	must(t, w.end())
}
