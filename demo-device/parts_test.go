package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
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

// After a stand-still the next picture is a key frame, also when the page moves no more.
func TestOutboxAfterAStandstill(t *testing.T) {
	now := time.Unix(1000, 0)
	asked := make(chan struct{}, 2)
	o := newOutbox(func() {}, func() { asked <- struct{}{} })
	o.now = func() time.Time { return now }
	o.picture([]byte("p1"), false)
	o.message([]byte("state"))
	o.picture([]byte("p2"), false)
	now = now.Add(tooOld + 1)
	next := make(chan string)
	go func() {
		for range 2 {
			p, _ := o.take(context.Background())
			next <- text(p.data)
		}
	}()
	if got := <-next; got != "state" {
		t.Fatalf("the visitor sees the past: %s", got)
	}
	<-asked
	o.picture([]byte("p3"), false)
	o.picture([]byte("K4"), true)
	if got := <-next; got != "K4" {
		t.Fatalf("no key frame after a stand-still: %s", got)
	}
}

// A visitor who takes nothing for a minute: what waits for him does not grow, and is never old.
func TestOutboxHasAnEnd(t *testing.T) {
	now := time.Unix(1000, 0)
	o := newOutbox(func() {}, func() {})
	o.now = func() time.Time { return now }
	for range 60 * perSecond {
		o.picture([]byte("p"), false)
		if len(o.waiting) > perSecond/2+2 {
			t.Fatalf("%d pictures wait, from more than half a second", len(o.waiting))
		}
		now = now.Add(time.Second / perSecond)
	}
}

// While there is no connection nothing waits, and that does not count as a slow line: the pictures of the next
// connection would be bad.
func TestOutboxWithoutAConnection(t *testing.T) {
	now := time.Unix(1000, 0)
	slower := 0
	o := newOutbox(func() { slower++ }, func() {})
	o.now = func() time.Time { return now }
	o.picture([]byte("K1"), true)
	o.lost()
	for range 60 * perSecond {
		o.picture([]byte("p"), false)
		now = now.Add(time.Second / perSecond)
	}
	if len(o.waiting) != 0 || slower != 0 {
		t.Errorf("%d wait, slower %d times", len(o.waiting), slower)
	}
	o.restart([]byte("hello"))
	o.picture([]byte("p2"), false)
	o.picture([]byte("K3"), true)
	if got := o.all(t); !slices.Equal(got, []string{"hello", "K3"}) || slower != 0 {
		t.Fatalf("the next connection: %v", got)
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
	if p.ask(900000, at.Add(time.Second)) != leastKbps {
		t.Fatal("the line from here does not carry more because the visitor can take it")
	}
	at = at.Add(10 * time.Second)
	if p.ask(1, at) != leastKbps || p.ask(900000, at) != mostKbps {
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

// Whoever sends without an end only fills his own line, and that has one.
func TestHandsHaveAnEnd(t *testing.T) {
	h := newHands()
	for range 100 {
		h.put(wire.Message{T: "text", Text: strings.Repeat("好", 1000)})
	}
	for _, m := range h.waiting {
		if len(m.Text) > 13_000 {
			t.Errorf("a text of %d bytes", len(m.Text))
		}
	}
	for range 3000 {
		h.put(wire.Message{T: "key", Key: "enter"})
	}
	if len(h.waiting) > 1000 {
		t.Errorf("%d wait", len(h.waiting))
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
	const off = "\t<key>com.apple.mediaanalysisd</key>\n\t<true/>\n\t<key>com.apple.parsecd</key>\n\t<true/>\n\t<key>com.apple.parsec-fbf</key>\n\t<true/>\n"
	must(t, quieten(file, false))
	first, err := os.ReadFile(file)
	must(t, err)
	if want := strings.Replace(noServices, "</dict>", off+"</dict>", 1); string(first) != want {
		t.Errorf("a new file: %s", first)
	}
	for before, after := range map[string]string{
		string(first): string(first),
		// The phone has switched one of them on, and another one off. Only the first is ours.
		"<dict>\n\t<key>com.example</key>\n\t<true/>\n</dict>\n</plist>": "<dict>\n\t<key>com.example</key>\n\t<true/>\n" + off + "</dict>\n</plist>",
		strings.Replace(string(first), "parsecd</key>\n\t<true/>", "parsecd</key><false/>\n\t<key>com.example</key>\n\t<false/>", 1): strings.Replace(string(first),
			"parsecd</key>\n\t<true/>", "parsecd</key>\n\t<true/>\n\t<key>com.example</key>\n\t<false/>", 1),
		"<plist version=\"1.0\">\n<dict/>\n</plist>\n": "<plist version=\"1.0\">\n<dict>\n" + off + "</dict>\n</plist>\n",
	} {
		must(t, os.WriteFile(file, []byte(before), 0o600))
		must(t, quieten(file, false))
		if raw, _ := os.ReadFile(file); string(raw) != after {
			t.Errorf("%q became %q", before, raw)
		}
	}
	must(t, os.WriteFile(file, []byte("bplist00"), 0o600))
	if raw, _ := os.ReadFile(file); quieten(file, false) == nil || string(raw) != "bplist00" {
		t.Error("a file that is not understood was changed")
	}
}

func TestChoose(t *testing.T) {
	if p, err := choose(phones, ""); err != nil || p.UDID != "SEVENTEEN" {
		t.Fatalf("%+v, %v", p, err)
	}
	if p, err := choose(strings.ReplaceAll(phones, "iPhone 1", "iPhone Air 1"), ""); err != nil || !strings.HasPrefix(p.UDID, "PRO") && p.UDID != "E" && p.UDID != "SEVENTEEN" && p.UDID != "SIXTEEN" {
		t.Fatalf("no plain one: %+v, %v", p, err)
	}
	if _, err := choose(`{"devices":{}}`, ""); err == nil {
		t.Fatal("no phone, no error")
	}
}

// What Xcode 26.5 said when the sign did not link, and what else a linker says.
func TestFirstError(t *testing.T) {
	for said, want := range map[string]string{
		"Undefined symbols for architecture arm64:\n  \"_CGRectInset\", referenced from:\n      -[Sign scene:willConnectToSession:options:] in sign-403bc3.o\n" +
			"ld: symbol(s) not found for architecture arm64\nclang: error: linker command failed with exit code 1 (use -v to see invocation)\n": "the linker does not find _CGRectInset (missing: 1)",
		"ld: warning: an old file\nld: framework 'UIKitt' not found\nclang: error: linker command failed with exit code 1 (use -v to see invocation)\n": "ld: framework 'UIKitt' not found",
		"a.swift:1:2: warning: no\na.swift:3:4: error: first\n  | `- error: first\nb.m:5:6: fatal error: second\n":                                      "a.swift:3:4: error: first (errors: 2)",
		"xcrun: error: SDK \"x\" cannot be located": "xcrun: error: SDK \"x\" cannot be located (errors: 1)",
		"something else\n":                          "something else",
	} {
		if got := firstError(said); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// The linker of a Mac is not here. But the sign calls functions of CoreGraphics, and its flags have to name that.
func TestFrameworksOfTheSign(t *testing.T) {
	raw, err := os.ReadFile("sign/sign.m")
	must(t, err)
	i := slices.IndexFunc(sources, func(s source) bool { return s.file == "sign.m" })
	for prefix, framework := range map[string]string{"UI": "UIKit", "NS": "Foundation", "CG": "CoreGraphics"} {
		if regexp.MustCompile(`\b`+prefix+`[A-Z]\w*\(`).Match(raw) && !slices.Contains(sources[i].how, framework) {
			t.Errorf("sign.m calls %s", framework)
		}
	}
}
