//go:build integration

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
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

// An iPhone that has no Mac (docs/contracts/sign-in-help-find-v1.md): the real program-gateway with its database, and
// a made-up Mac at the end of a real line.

type seeker struct {
	public ed25519.PublicKey
	key    ed25519.PrivateKey
}

func newSeeker(t *testing.T) seeker {
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return seeker{public, key}
}

var b64 = base64.RawURLEncoding.EncodeToString

// looks is written after the text of the contract.
func (s seeker) looks(ticket []byte) string {
	nonce, now := make([]byte, 16), uint64(time.Now().Unix()) //nolint:gosec // it is not negative
	_, _ = rand.Read(nonce)
	over := slices.Concat([]byte("iogrid sign-in help 1 find\x00"), binary.BigEndian.AppendUint64(nil, now), nonce, s.public)
	question := map[string]any{"v": 1, "phone": b64(s.public), "time": now, "nonce": b64(nonce), "sig": b64(ed25519.Sign(s.key, over))}
	if ticket != nil {
		question["ticket"] = b64(ticket)
	}
	raw, _ := json.Marshal(question)
	return string(raw)
}

func (h *house) find(s seeker, ticket []byte) (status int, answer, wait string) {
	h.Helper()
	r, err := http.NewRequest("POST", h.customer.url()+"/v1/sign-in-help/find", strings.NewReader(s.looks(ticket)))
	if err != nil {
		h.Fatal(err)
	}
	r.Header.Set("X-Forwarded-For", iPhone)
	resp, err := customers.Do(r)
	if err != nil {
		h.Error(err)
		return 0, "", ""
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.Error(err)
	}
	return resp.StatusCode, string(b), resp.Header.Get("Retry-After")
}

func (h *house) finds(when string, s seeker, ticket []byte, want string) {
	h.Helper()
	if status, body, _ := h.find(s, ticket); !strings.Contains(body, `"`+want+`"`) || (status == http.StatusOK) != (want == itsPlace) {
		h.Errorf("%s: %d %s, want %s", when, status, body, want)
	}
}

func TestAnIPhoneFindsAMac(t *testing.T) {
	h := build(t)
	traces := newCollector(t)
	good, over, wrong, single := make([]byte, 32), make([]byte, 32), make([]byte, 32), make([]byte, 32)
	for _, ticket := range [][]byte{good, over, wrong, single} {
		_, _ = rand.Read(ticket)
	}
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	setting := fmt.Sprintf("%x=2,%s %x=9,%s %x=1,%s", sha256.Sum256(good), later,
		sha256.Sum256(over), time.Now().Add(-time.Second).UTC().Format(time.RFC3339), sha256.Sum256(single), later)
	plain := h.env
	h.env = append(slices.Clone(plain), "PROGRAM_GATEWAY_SIGN_IN_HELP=on", "LOG_LEVEL=debug", "OTEL_EXPORTER_OTLP_ENDPOINT="+traces.URL, findTickets+"="+setting)
	pod, addr := h.pod()
	h.way, h.customer = newCable(t, addr), newCable(t, addr)
	h.order()
	first := newSeeker(t)
	h.finds("no Mac is there", first, good, "none_free")

	// This one helps its own person alone, or its program is from before other people could come.
	alone := h.mac(pod, "alone", computer, h.credential)
	h.finds("a Mac for its own person", first, good, "none_free")
	if alone.count != 0 {
		t.Errorf("it got %d questions", alone.count)
	}
	m := h.macSays(pod, "for others", computer, h.credential, line.Message{Help: itsPlace, HelpOthers: true})
	h.finds("without its ticket, which it has shown once", first, nil, itsPlace)
	for when, ticket := range map[string][]byte{"without a ticket": nil, "with a wrong one": wrong, "with one that is over": over} {
		s := newSeeker(t)
		for i := range 5 {
			if status, body, wait := h.find(s, ticket); status != http.StatusServiceUnavailable || !strings.Contains(body, `"none_free"`) || wait != "" {
				t.Errorf("%s, question %d: %d %s, wait %q", when, i, status, body, wait)
			}
		}
	}
	// This was the fourth time.
	if status, body, wait := h.find(first, good); status != http.StatusTooManyRequests || !strings.Contains(body, `"enough"`) || wait == "" || len(wait) > 2 || wait > "30" && len(wait) == 2 {
		t.Errorf("the fourth question: %d %s, wait %q", status, body, wait)
	}

	// Five more at the same moment, each three times: one of them is the second, and there is no third.
	var all sync.WaitGroup
	var mu sync.Mutex
	in := map[int]int{}
	for i := range 5 {
		s := newSeeker(t)
		for range 3 {
			all.Go(func() {
				if status, body, _ := h.find(s, good); status == http.StatusOK {
					mu.Lock()
					defer mu.Unlock()
					in[i]++
				} else if !strings.Contains(body, `"none_free"`) {
					t.Errorf("%d %s", status, body)
				}
			})
		}
	}
	all.Wait()
	if len(in) != 1 {
		t.Errorf("%d of five found a Mac with a ticket for one more", len(in))
	}
	for _, times := range in {
		if times != 3 {
			t.Errorf("one iPhone got two different answers at the same moment")
		}
	}
	m.mu.Lock()
	asked := map[string]bool{}
	for _, question := range m.looks {
		var its struct{ Phone string }
		if err := json.Unmarshal([]byte(question), &its); err != nil {
			t.Error(err)
		}
		asked[its.Phone] = true
		if strings.Contains(question, "ticket") || strings.Contains(question, b64(good)) {
			t.Errorf("the Mac got the ticket: %s", question)
		}
	}
	if len(asked) != 2 || m.strange != nil {
		t.Errorf("the Mac was asked for %d iPhones; %q", len(asked), m.strange)
	}
	m.mu.Unlock()
	// Nobody can say this to a Mac himself, not even who knows its place.
	if status, _, _ := h.question(itsPlace, "let-in", first.looks(nil)); status != http.StatusNotFound {
		t.Errorf("let-in from outside: %d", status)
	}

	// The Mac goes away between find and ask, and comes back.
	guest := newSeeker(t)
	h.finds("a guest", guest, single, itsPlace)
	h.way.cut()
	<-m.ended
	h.refuses("its Mac is gone", itsPlace, "x", http.StatusServiceUnavailable, "mac_gone")
	h.finds("while its Mac is gone", guest, nil, "none_free")
	h.macSays(pod, "back", computer, h.credential, line.Message{Help: itsPlace, HelpOthers: true})
	h.finds("its Mac is back", guest, nil, itsPlace)
	if status, body, _ := h.question(itsPlace, "ask", "whose"); status != http.StatusOK || body != "back" {
		t.Errorf("a question to it: %d %s", status, body)
	}

	log := h.hides(pod, traces, b64(first.public), b64(good), b64(over), b64(wrong), fmt.Sprintf("%x", sha256.Sum256(good)))
	for _, ended := range []string{"answered", "none_free"} {
		if !strings.Contains(log, `"an iPhone looked for a Mac","service":"program-gateway","ended":"`+ended+`"}`) {
			t.Errorf("the log does not say that a search ended with %s, or says more", ended)
		}
	}

	// The list outlives the pod, and the ticket.
	h.env = append(slices.Clone(plain), "PROGRAM_GATEWAY_SIGN_IN_HELP=on", fmt.Sprintf("%s=%x=2,2020-01-01T00:00:00Z", findTickets, sha256.Sum256(good)))
	next, addr := h.pod()
	h.way, h.customer = newCable(t, addr), newCable(t, addr)
	h.macSays(next, "next", computer, h.credential, line.Message{Help: itsPlace, HelpOthers: true})
	h.finds("at the next pod", first, good, itsPlace)
	h.finds("a new one there", newSeeker(t), good, "none_free")

	// A slip in the setting ends no speech and no line.
	h.env = append(slices.Clone(plain), "PROGRAM_GATEWAY_SIGN_IN_HELP=on", findTickets+"="+b64(good))
	slip, addr := h.pod()
	h.way, h.customer = newCable(t, addr), newCable(t, addr)
	h.macSays(slip, "at a slip", computer, h.credential, line.Message{Help: itsPlace, HelpOthers: true})
	h.works()
	h.finds("after a slip", first, good, "none_free")
	if log := slip.log.String(); strings.Count(log, `"level":"ERROR"`) != 1 || !strings.Contains(log, findTickets) || strings.Contains(log, b64(good)) {
		t.Errorf("the log after a slip: %s", log)
	}
}
