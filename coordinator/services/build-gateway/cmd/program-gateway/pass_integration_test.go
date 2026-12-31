//go:build integration

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// passOf is written after the text of the contract. finds puts it into the question as it puts a ticket there.
func passOf(key ed25519.PrivateKey, seat []byte, until time.Time) []byte {
	b := binary.BigEndian.AppendUint64([]byte{1}, uint64(until.Unix())) //nolint:gosec // it is not negative
	b = append(b, seat...)
	return append(b, ed25519.Sign(key, append([]byte("door pass 1"), b...))...)
}

// The real program-gateway with its database: the first day of the passes, a second pod, and the end of the old ticket.
func TestAnIPhoneFindsAMacWithAPass(t *testing.T) {
	h := build(t)
	traces := newCollector(t)
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	seat, other, ticket := make([]byte, 32), make([]byte, 32), make([]byte, 32)
	for _, b := range [][]byte{seat, other, ticket} {
		_, _ = rand.Read(b)
	}
	in := func(d time.Duration) time.Time { return time.Now().Add(d) }
	tickets := fmt.Sprintf("%s=%x=9,%s", findTickets, sha256.Sum256(ticket), in(time.Hour).UTC().Format(time.RFC3339))
	plain := append(slices.Clone(h.env), "PROGRAM_GATEWAY_SIGN_IN_HELP=on", "LOG_LEVEL=debug", "OTEL_EXPORTER_OTLP_ENDPOINT="+traces.URL)
	open := func(name string, more ...string) *started {
		t.Helper()
		h.env = append(slices.Clone(plain), more...)
		pod, addr := h.pod()
		h.way, h.customer = newCable(t, addr), newCable(t, addr)
		h.macSays(pod, name, computer, h.credential, line.Message{Help: itsPlace, HelpOthers: true})
		return pod
	}
	pass := passOf(key, seat, in(time.Hour))
	first := newSeeker(t)

	// As it is after the roll-out.
	open("without a key", tickets)
	h.finds("a pass without a key in the setting", first, pass, "none_free")
	h.finds("the old ticket", newSeeker(t), ticket, itsPlace)

	pod := open("with a key", tickets, findPassKeys+"="+b64(public))
	h.finds("the old ticket beside a key", newSeeker(t), ticket, itsPlace)
	// The same pass at the same moment, as after a lost answer: one iPhone, which counts once.
	var all sync.WaitGroup
	for range 3 {
		all.Go(func() { h.finds("the same pass three times at once", first, pass, itsPlace) })
	}
	all.Wait()
	for when, bad := range map[string][]byte{
		"of somebody else": passOf(stranger, seat, in(time.Hour)), "over": passOf(key, seat, in(-time.Second)), "good for too long": passOf(key, seat, in(3*time.Hour)),
	} {
		h.finds(when, newSeeker(t), bad, "none_free")
	}
	second := newSeeker(t)
	h.finds("a second iPhone of the seat on the same day", second, pass, "none_free")
	resp, err := http.Get(h.customer.url() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	numbers, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`{step="good",what="pass"} 3`, `{step="good",what="ticket"} 1`, `{step="signature",what="pass"} 1`, `{step="time",what="pass"} 2`, `{step="seat",what="pass"} 1`,
	} {
		if !strings.Contains(string(numbers), "iogrid_help_find_brought_total"+line+"\n") {
			t.Errorf("our numbers do not say %s", line)
		}
	}
	sum := sha256.Sum256(seat)
	h.hides(pod, traces, b64(pass), b64(seat), b64(sum[:]), fmt.Sprintf("%x", seat), fmt.Sprintf("%x", sum), b64(first.public), b64(public))

	// Another pod knows them all, and the old ticket has gone.
	open("at the next pod", findPassKeys+"="+b64(public))
	h.finds("at the next pod", first, nil, itsPlace)
	if _, err := h.db.Exec(t.Context(), `UPDATE sign_in_help_seats SET came_at = came_at - interval '1 day' WHERE seat_hash = $1`, sum[:]); err != nil {
		t.Fatal(err)
	}
	h.finds("the second iPhone a day later", second, passOf(key, seat, in(time.Hour)), itsPlace)
	h.finds("a third iPhone of the seat", newSeeker(t), passOf(key, seat, in(time.Hour)), "none_free")
	h.finds("another seat", newSeeker(t), passOf(key, other, in(time.Hour)), itsPlace)
	h.finds("the old ticket, which has gone", newSeeker(t), ticket, "none_free")

	// A slip in the setting ends no speech and no line, and says nothing of what stands there.
	slip := open("at a slip", tickets, findPassKeys+"="+b64(key))
	h.works()
	h.finds("a pass after a slip", newSeeker(t), passOf(key, other, in(time.Hour)), "none_free")
	h.finds("the old ticket after a slip", newSeeker(t), ticket, itsPlace)
	if log := slip.log.String(); strings.Count(log, `"level":"ERROR"`) != 1 || !strings.Contains(log, findPassKeys) || strings.Contains(log, b64(key)) {
		t.Errorf("the log after a slip: %s", log)
	}
}
