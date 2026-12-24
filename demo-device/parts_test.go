package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

func text(data []byte) string { return string(data) }

func (o *outbox) all(t *testing.T) (list []string) {
	t.Helper()
	for {
		o.mu.Lock()
		n := len(o.waiting)
		o.mu.Unlock()
		if n == 0 {
			return list
		}
		p, err := o.take(context.Background())
		must(t, err)
		list = append(list, text(p.data))
	}
}

func TestOutboxDropsUpToTheNextKeyFrame(t *testing.T) {
	now := time.Unix(1000, 0)
	slower, asked := 0, 0
	o := newOutbox(func() { slower++ }, func() { asked++ })
	o.now = func() time.Time { return now }
	o.picture([]byte("K1"), true)
	o.picture([]byte("p2"), false)
	o.message([]byte("state"))
	now = now.Add(tooOld)
	o.picture([]byte("p3"), false)
	if got := o.all(t); !slices.Equal(got, []string{"K1", "p2", "state", "p3"}) || slower != 0 {
		t.Fatalf("nothing is late yet: %v, %d", got, slower)
	}

	o.picture([]byte("p4"), false)
	o.message([]byte("keyboard"))
	now = now.Add(tooOld + 1)
	o.picture([]byte("p5"), false)
	o.picture([]byte("p6"), false)
	if got := o.all(t); !slices.Equal(got, []string{"keyboard"}) || slower != 1 {
		t.Fatalf("what is late stays, or a message is lost: %v, %d", got, slower)
	}
	// Only when the connection takes something again a key frame is asked for, and once.
	if asked != 0 {
		t.Fatal("asked for a key frame too early")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	for range 2 {
		if _, err := o.take(ctx); err == nil {
			t.Fatal("there is nothing to take")
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times for a key frame", asked)
	}
	o.picture([]byte("p7"), false)
	o.message([]byte("hello"))
	o.picture([]byte("K8"), true)
	o.picture([]byte("p9"), false)
	if got := o.all(t); !slices.Equal(got, []string{"hello", "K8", "p9"}) {
		t.Fatalf("after the key frame: %v", got)
	}
	if sent, dropped, _ := o.counts(); sent != 5 || dropped != 4 {
		t.Errorf("%d sent, %d dropped", sent, dropped)
	}
}

func TestOutboxKeyFrameReplacesWhatWaits(t *testing.T) {
	o := newOutbox(func() {}, func() {})
	o.picture([]byte("K1"), true)
	o.message([]byte("hello"))
	o.picture([]byte("K2"), true)
	if got := o.all(t); !slices.Equal(got, []string{"hello", "K2"}) {
		t.Fatal(got)
	}
	o.picture(make([]byte, wire.MaxPicture+1), true)
	o.picture([]byte("p"), false)
	if got := o.all(t); len(got) != 0 {
		t.Fatal("a picture that the relay does not take was sent, or one that builds on it")
	}
}

func TestPace(t *testing.T) {
	p := newPace()
	at := time.Unix(1000, 0)
	if kbps, changed := p.less(at); kbps != 1750 || !changed {
		t.Fatal(kbps, changed)
	}
	if _, changed := p.less(at.Add(time.Second / 2)); changed {
		t.Fatal("twice in a second")
	}
	if _, changed := p.again(at.Add(4 * time.Second)); changed {
		t.Fatal("up too early")
	}
	at = at.Add(5 * time.Second)
	if kbps, changed := p.again(at); kbps != 2100 || !changed {
		t.Fatal(kbps, changed)
	}
	for range 20 {
		at = at.Add(5 * time.Second)
		p.again(at)
	}
	if p.kbps() != usualKbps {
		t.Fatal("more or less than asked for:", p.kbps())
	}
	for range 20 {
		at = at.Add(time.Second)
		p.less(at)
	}
	if p.kbps() != leastKbps {
		t.Fatal("below the least:", p.kbps())
	}
	if p.ask(1) != leastKbps || p.ask(900000) != mostKbps {
		t.Fatal("no limits")
	}
}

func TestHands(t *testing.T) {
	h := newHands()
	for _, m := range []wire.Message{
		{T: "touch", Phase: "down", X: 0.1}, {T: "touch", Phase: "move", X: 0.2}, {T: "touch", Phase: "move", X: 0.3},
		{T: "touch", Phase: "move", X: 0.4, ID: 1}, {T: "touch", Phase: "up", X: 0.3},
		{T: "text", Text: "Gr"}, {T: "text", Text: "ü"}, {T: "key", Key: "enter"}, {T: "text", Text: "x"},
	} {
		h.put(m)
	}
	var got []string
	for range 7 {
		m, err := h.take(context.Background())
		must(t, err)
		got = append(got, m.T+m.Phase+m.Text+m.Key)
		if m.Phase == "move" && m.ID == 0 && m.X != 0.3 {
			t.Error("not the last place of the finger")
		}
	}
	if want := []string{"touchdown", "touchmove", "touchmove", "touchup", "textGrü", "keyenter", "textx"}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

func TestStrokes(t *testing.T) {
	for text, want := range map[string][]stroke{
		"aZ 1!":        {{4, 0}, {29, shift}, {44, 0}, {30, 0}, {30, shift}},
		"0)\n\t":       {{39, 0}, {39, shift}, {40, 0}, {43, 0}},
		"-_=+[{]}\\|-": {{45, 0}, {45, shift}, {46, 0}, {46, shift}, {47, 0}, {47, shift}, {48, 0}, {48, shift}, {49, 0}, {49, shift}, {45, 0}},
		";:`~,<.>/?":   {{51, 0}, {51, shift}, {53, 0}, {53, shift}, {54, 0}, {54, shift}, {55, 0}, {55, shift}, {56, 0}, {56, shift}},
	} {
		if got, ok := strokes(text); !ok || !slices.Equal(got, want) {
			t.Errorf("%q: %v", text, got)
		}
	}
	for r := rune(32); r < 127; r++ {
		if _, ok := strokes(string(r)); ok == (r == '"' || r == '\'') {
			t.Errorf("%q: keys: %v", r, ok)
		}
	}
	for _, text := range []string{"Grüße", "مرحبا", "👋", "“", "\x7f", "it's", "a--b"} {
		if _, ok := strokes(text); ok {
			t.Errorf("%q has no keys, or iOS changes it", text)
		}
	}
}

func TestQuieten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "device", "disabled.plist")
	must(t, quieten(file))
	first, err := os.ReadFile(file)
	must(t, err)
	if n := strings.Count(string(first), "<true/>"); n != len(notNeeded) || n < 90 || !strings.Contains(string(first), "\t<key>com.apple.mediaanalysisd</key>\n\t<true/>\n") {
		t.Errorf("%d services", n)
	}
	must(t, quieten(file))
	if again, _ := os.ReadFile(file); string(again) != string(first) {
		t.Error("a second time changes the file")
	}
	// What the phone has written itself stays.
	must(t, os.WriteFile(file, []byte(`<plist version="1.0"><dict><key>com.apple.newsd</key> <false/><key>com.example</key><true/></dict></plist>`), 0o600))
	must(t, quieten(file))
	raw, _ := os.ReadFile(file)
	for _, want := range []string{"<key>com.apple.newsd</key>\n\t<false/>", "<key>com.example</key>\n\t<true/>", "<key>com.apple.tipsd</key>\n\t<true/>"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("%q is not there", want)
		}
	}
	for _, other := range []string{"bplist00", `<plist version="1.0"><dict><key>a</key><string>b</string></dict></plist>`} {
		must(t, os.WriteFile(file, []byte(other), 0o600))
		if raw, _ := os.ReadFile(file); quieten(file) == nil || string(raw) != other {
			t.Errorf("a file that is not understood was changed: %q", other)
		}
	}
}

func TestChoose(t *testing.T) {
	if p, err := choose(phones); err != nil || p.UDID != "SEVENTEEN" {
		t.Fatalf("%+v, %v", p, err)
	}
	if p, err := choose(strings.ReplaceAll(phones, "iPhone 1", "iPhone Air 1")); err != nil || p.UDID != "E" && p.UDID != "PRO" && p.UDID != "SEVENTEEN" && p.UDID != "SIXTEEN" {
		t.Fatalf("no plain one: %+v, %v", p, err)
	}
	if _, err := choose(`{"devices":{}}`); err == nil {
		t.Fatal("no phone, no error")
	}
}
