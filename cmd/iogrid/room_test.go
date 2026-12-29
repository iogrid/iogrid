package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/room"
)

const (
	roomOrder = "0123456789abcdef0123456789abcdef"
	roomRun   = "00112233445566778899aabbccddeeff"
)

// aRoomForTest is ioGrid and a room in one: it publishes its key, signs passes, and has the key of the room.
type aRoomForTest struct {
	signs ed25519.PrivateKey
	room  *ecdh.PrivateKey
	keys  *room.KeySource
}

func newRoomForTest(t *testing.T) aRoomForTest {
	t.Helper()
	public, signs, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(room.NewKeys(public))
	}))
	t.Cleanup(srv.Close)
	return aRoomForTest{signs, key, room.NewKeySource(srv.URL, nil)}
}

func (r aRoomForTest) pass(t *testing.T, change func(*room.Pass)) string {
	t.Helper()
	now := time.Now()
	p := room.Pass{ID: roomRun, From: now, Until: now.Add(room.Longest), Order: roomOrder, Run: roomRun,
		Level: room.Sealed, Checked: true, Version: "0.1.10", Room: r.room.PublicKey().Bytes()}
	if change != nil {
		change(&p)
	}
	text, err := room.Sign(p, r.signs)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// closer asks for a pass and gets these, one after the other.
func (r aRoomForTest) closer(said *strings.Builder, passes ...string) *roomCloser {
	return &roomCloser{
		keys:  r.keys,
		needs: room.Needs{Order: roomOrder, Level: room.Sealed, Checked: true, Version: "0.1.10"},
		pass: func(context.Context) (string, error) {
			if len(passes) == 0 {
				return "", errors.New("it asks again")
			}
			next := passes[0]
			passes = passes[1:]
			return next, nil
		},
		say:   func(format string, args ...any) { fmt.Fprintf(said, format+"\n", args...) },
		every: time.Millisecond,
	}
}

// open is what the room does. Its content here is one piece.
func (r aRoomForTest) open(t *testing.T, text string, envelope []byte) string {
	t.Helper()
	key, err := hpke.DHKEM(ecdh.X25519()).NewPrivateKey(r.room.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	which := sha256.Sum256([]byte(text))
	info := slices.Concat([]byte("iogrid envelope 1 room\x00"+roomRun), which[:])
	from, err := hpke.NewRecipient(envelope[40:72], key, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		t.Fatal(err)
	}
	content, err := from.Open([]byte{1}, envelope[72:])
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestRoomCloser_WaitsAndClosesForTheRoom(t *testing.T) {
	r := newRoomForTest(t)
	var said strings.Builder
	old := r.pass(t, func(p *room.Pass) { p.From, p.Until = p.From.Add(-time.Hour), p.Until.Add(-time.Hour) })
	good := r.pass(t, nil)
	var closed bytes.Buffer
	text, err := r.closer(&said, "", "", "", old, good).close(t.Context(), &closed, strings.NewReader("a setting"))
	if err != nil || text != good {
		t.Fatalf("%q, %v", text, err)
	}
	if got := r.open(t, text, closed.Bytes()); got != "a setting" {
		t.Errorf("the room reads %q", got)
	}
	if bytes.Contains(closed.Bytes(), []byte("a setting")) {
		t.Error("it is not closed")
	}
	if strings.Count(said.String(), "Waiting for a computer") != 1 || !strings.Contains(said.String(), "is the clock of this computer right?") {
		t.Errorf("it has said %q", said.String())
	}
}

// Not one byte goes out for a computer that is not what was asked for.
func TestRoomCloser_SendsNothingToAnotherRoom(t *testing.T) {
	r, stranger := newRoomForTest(t), newRoomForTest(t)
	for name, c := range map[string]struct {
		pass string
		says string
	}{
		"a lower level":           {r.pass(t, func(p *room.Pass) { p.Level = room.Standard }), "level of protection"},
		"an owner nobody knows":   {r.pass(t, func(p *room.Pass) { p.Checked = false }), "has not checked the owner"},
		"an old program":          {r.pass(t, func(p *room.Pass) { p.Version = "0.1.9" }), "too old"},
		"another order":           {r.pass(t, func(p *room.Pass) { p.Order = roomRun }), "no good pass for this order"},
		"signed by somebody else": {stranger.pass(t, nil), "no good pass for this order"},
		"no pass":                 {"x", "no good pass for this order"},
		"this clock is behind": {r.pass(t, func(p *room.Pass) { p.From, p.Until = p.From.Add(time.Hour), p.Until.Add(time.Hour) }),
			"clock of this computer is behind"},
	} {
		t.Run(name, func(t *testing.T) {
			var said strings.Builder
			var closed bytes.Buffer
			_, err := r.closer(&said, c.pass).close(t.Context(), &closed, strings.NewReader("a setting"))
			if err == nil || !strings.HasPrefix(err.Error(), "nothing was sent: ") || !strings.Contains(err.Error(), c.says) {
				t.Errorf("the answer is %v, want %q", err, c.says)
			}
			if closed.Len() != 0 {
				t.Errorf("%d bytes went out", closed.Len())
			}
		})
	}
}

func TestRoomCloser_EndsWhenItIsToldTo(t *testing.T) {
	r := newRoomForTest(t)
	ctx, stop := context.WithCancel(t.Context())
	var said strings.Builder
	c := r.closer(&said)
	c.every = time.Hour
	c.pass = func(context.Context) (string, error) { stop(); return "", nil }
	if _, err := c.close(ctx, &bytes.Buffer{}, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Errorf("the answer is %v", err)
	}
}
