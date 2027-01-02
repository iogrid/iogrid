package way

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/direct"
)

// A customer's door is our program on the customer's machine. It comes with a pass, which names its own key and the one
// computer that it may go to (docs/contracts/direct-v1.md, ADR 0038). We bring the two together, as a device and a home,
// and the computer checks the pass once more by itself.

// Door is what a pass says about whoever shows it.
type Door struct {
	// From is the WireGuard key of the door, and To that of the computer.
	From, To [32]byte
	// JTI is the number of the pass, and ToID its mark of the computer ([direct.ComputerMark]).
	JTI, ToID string
	// Own: the computer belongs to the customer, so both may stand in the same house.
	Own bool
	// Expires: from then on the pass is worth nothing.
	Expires time.Time
}

// ErrNoPass: this pass opens nothing, or nothing any more.
var ErrNoPass = errors.New("way: this pass does not count")

// isPass tells a pass from what a computer shows, which is a signed text as well.
func isPass(token string) bool {
	head, _, _ := strings.Cut(token, ".")
	text, err := base64.RawURLEncoding.DecodeString(head)
	var is struct {
		Typ string `json:"typ"`
	}
	return err == nil && json.Unmarshal(text, &is) == nil && is.Typ == "iogrid-direct+jwt"
}

func (h *Hub) door(ctx context.Context, token, address string) (*line, error) {
	if h.cfg.Doors == nil {
		return nil, ErrNoPass
	}
	d, err := h.cfg.Doors(ctx, token)
	if err != nil {
		return nil, err
	}
	return &line{id: "door:" + text32(d.From[:]) + text32(d.To[:]), key: d.From[:], door: &d, pass: token, address: address, ready: make(chan struct{}, 1)}, nil
}

// text32 writes a key as a pass does.
func text32(key []byte) string { return base64.RawURLEncoding.EncodeToString(key) }

// isFor says whether this is a door whose pass is for this computer. The key alone does not say so: any computer can name
// the key of another one, and would get the doors of that one while it is away.
func (l *line) isFor(home *line) bool {
	return l.door != nil && bytes.Equal(home.key, l.door.To[:]) && direct.ComputerMark(l.door.JTI, home.id) == l.door.ToID
}

// goesTo says whether this is a door that may come to this computer now. In which country that stands is for the VPN.
func (l *line) goesTo(home *line) bool { return home.customers && l.isFor(home) }

// tellDoors tells the doors of a computer whether it is here now. With the lock of the hub.
func (h *Hub) tellDoors(home *line) {
	for _, l := range h.devices {
		if l.isFor(home) {
			l.say(words{T: "homes", Homes: h.homesOf(l)})
		}
	}
}

// takesCustomers: the owner of a computer has said yes to customers, or no. The computer ends by itself what is there.
func (h *Hub) takesCustomers(l *line, yes bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.customers == yes || h.homes[l.id] != l {
		return
	}
	l.customers = yes
	h.tellDoors(l)
}

// ---- How two ends look from outside ----

// look is how the internet sees an end: reach is usual (one port outside for everybody), hard (another one for each)
// or none (no UDP at all), and v6 says that it has an IPv6 address that others reach.
type look struct {
	reach string
	v6    bool
}

func lookOf(said words) look {
	switch said.Reach {
	case "", "usual":
		return look{"usual", said.V6}
	case "hard":
		return look{"hard", said.V6}
	}
	return look{"none", said.V6}
}

// meets says whether a direct way between the two can open at all.
func (a look) meets(b look) bool {
	return a.v6 && b.v6 || a.reach != "none" && b.reach != "none" && (a.reach != "hard" || b.reach != "hard")
}

// seenAs: an end says how it looks. Of each line the first such word counts in the numbers. With the lock of the hub.
func (h *Hub) seenAs(l *line, said words) {
	l.look = lookOf(said)
	if said.Reach == "" || l.isCounted {
		return
	}
	l.isCounted = true
	end := "home"
	if !l.home {
		if end = l.kind(); end == "own" {
			end = "device"
		}
	}
	h.reaches.WithLabelValues(end, l.look.reach, fmt.Sprint(l.look.v6)).Inc()
}

// ---- For the one of our services that gives the passes ----

type computerHere struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	Reach     string `json:"reach"`
	V6        bool   `json:"v6"`
	Customers bool   `json:"customers"`
}

// computers are those of the named ones that are here now.
func (h *Hub) computers(w http.ResponseWriter, r *http.Request) {
	here := []computerHere{}
	h.mu.Lock()
	for _, id := range r.URL.Query()["id"] {
		if l := h.homes[id]; l != nil {
			here = append(here, computerHere{id, text32(l.key), l.look.reach, l.look.v6, l.customers && h.cfg.Doors != nil})
		}
	}
	h.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{"computers": here})
}

// carriers is for how many more pairs a computer could pass packets on. None does that yet.
func (h *Hub) carriers(w http.ResponseWriter, _ *http.Request) {
	answer(w, http.StatusOK, map[string]int{"free": 0})
}

// ---- The keys that sign the passes ----

const (
	// keysFresh is how long the keys count without a question, as their answer says; keysLast is how long they count
	// when nobody answers; keysAgain is the shortest time between two questions.
	keysFresh, keysLast, keysAgain = 10 * time.Minute, 24 * time.Hour, 10 * time.Second
)

// keyring are the keys at url.
type keyring struct {
	url    string
	client *http.Client

	mu         sync.Mutex
	keys       direct.Keys
	got, asked time.Time
	// question is the one that is on its way; there is never a second one.
	question *question
}

// question is one for the keys. When done is closed, err is what came of it.
type question struct {
	done chan struct{}
	err  error
}

// Passes reads a pass with the keys that are at this address. Until ctx ends it has them before somebody comes.
func Passes(ctx context.Context, keysURL string) (func(ctx context.Context, pass string) (Door, error), error) {
	if u, err := url.Parse(keysURL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("way: %q is no address of keys", keysURL)
	}
	k := &keyring{url: keysURL, client: &http.Client{Timeout: 3 * time.Second}}
	go k.keep(ctx)
	return k.read, nil
}

// keep asks for the keys at the start, and again before they are old. So no caller has to, and none can be in the way.
func (k *keyring) keep(ctx context.Context) {
	failed := false
	for {
		wait := keysFresh
		err := k.ask(ctx)
		if err != nil {
			wait = keysAgain
			if !errors.Is(err, errAsked) && ctx.Err() == nil && !failed {
				slog.WarnContext(ctx, "the keys of the passes cannot be read; the last good ones count for a day", slog.String("error", err.Error()))
			}
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// known are the keys that count, and from when they are.
func (k *keyring) known() (direct.Keys, time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.keys, k.got
}

func (k *keyring) read(ctx context.Context, pass string) (Door, error) {
	var failed error
	keys, got := k.known()
	if time.Since(got) > keysFresh {
		failed = k.ask(ctx)
		keys, got = k.known()
	}
	p, err := keys.Check(pass, time.Now())
	if errors.Is(err, direct.Signature) && failed == nil && k.ask(ctx) == nil { // it may be signed with a new one
		keys, got = k.known()
		p, err = keys.Check(pass, time.Now())
	}
	if time.Since(got) > keysLast {
		return Door{}, fmt.Errorf("way: nobody can read a pass: %w", failed)
	}
	if err != nil {
		return Door{}, fmt.Errorf("%w: %w", ErrNoPass, err)
	}
	return Door{From: p.From, To: p.To, JTI: p.JTI, ToID: p.ToID, Own: p.Own, Expires: p.Expires}, nil
}

var errAsked = errors.New("the keys were asked for a moment ago")

// ask gets the keys anew. Without an answer the last good ones stay. Whoever goes away ends only their own waiting, and
// never the question: a stranger could break off each time, and nobody would have the keys.
func (k *keyring) ask(ctx context.Context) error {
	k.mu.Lock()
	q := k.question
	if q == nil {
		if time.Since(k.asked) < keysAgain {
			k.mu.Unlock()
			return errAsked
		}
		q = &question{done: make(chan struct{})}
		k.question, k.asked = q, time.Now()
		go k.answer(context.WithoutCancel(ctx), q)
	}
	k.mu.Unlock()
	select {
	case <-q.done:
		return q.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (k *keyring) answer(ctx context.Context, q *question) {
	keys, err := k.fetch(ctx)
	k.mu.Lock()
	defer k.mu.Unlock()
	if err == nil {
		k.keys, k.got = keys, time.Now()
	}
	q.err, k.question = err, nil
	close(q.done)
}

func (k *keyring) fetch(ctx context.Context) (keys direct.Keys, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the keys: %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&keys); err != nil {
		return nil, fmt.Errorf("the keys: %w", err)
	}
	return keys, nil
}
