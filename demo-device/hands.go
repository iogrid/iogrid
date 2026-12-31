package main

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// hands is the queue of what the visitor does. Everything goes into the phone in the order in which he
// did it: a tap after a text must not come before it. While something takes long, a finger that moves
// is only at its last place, and texts become one.
type hands struct {
	mu      sync.Mutex
	waiting []wire.Message
	more    chan struct{}
}

func newHands() *hands { return &hands{more: make(chan struct{}, 1)} }

func (h *hands) put(m wire.Message) {
	h.mu.Lock()
	n := len(h.waiting)
	switch {
	case n > 0 && m.T == "touch" && m.Phase == "move" && h.waiting[n-1].T == "touch" && h.waiting[n-1].Phase == "move" && h.waiting[n-1].ID == m.ID:
		h.waiting[n-1] = m
	case n > 0 && m.T == "text" && h.waiting[n-1].T == "text" && len(h.waiting[n-1].Text) < 10_000:
		h.waiting[n-1].Text += m.Text
	case n >= 1000:
		// The app has not answered for minutes. More of the same helps nobody.
	default:
		h.waiting = append(h.waiting, m)
	}
	h.mu.Unlock()
	select {
	case h.more <- struct{}{}:
	default:
	}
}

func (h *hands) take(ctx context.Context) (wire.Message, error) {
	for {
		h.mu.Lock()
		if len(h.waiting) > 0 {
			m := h.waiting[0]
			h.waiting = h.waiting[1:]
			h.mu.Unlock()
			return m, nil
		}
		h.mu.Unlock()
		select {
		case <-h.more:
		case <-ctx.Done():
			return wire.Message{}, ctx.Err()
		}
	}
}

// forget takes the waiting ones of this kind out. The others stay, in their order.
func (h *hands) forget(what string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waiting = slices.DeleteFunc(h.waiting, func(m wire.Message) bool { return m.T == what })
}

// A key of the HID table 7, and the ones that are held with it: bit 1 = shift, bit 3 = command.
type stroke struct{ usage, held int }

const (
	shift   = 1 << 1
	command = 1 << 3
)

// The keys from 4 on of an American keyboard, without and with shift. A blank stands for a key that
// types nothing here.
const (
	plainKeys   = "abcdefghijklmnopqrstuvwxyz1234567890\n  \t -=[]\\ ;'`,./"
	shiftedKeys = "ABCDEFGHIJKLMNOPQRSTUVWXYZ!@#$%^&*()     _+{}| :\"~<>?"
	spaceKey    = 44
)

const enterKey, tabKey = 40, 43

var named = map[string]int{
	"enter": enterKey, "escape": 41, "delete": 42, "tab": tabKey,
	"arrow-right": 79, "arrow-left": 80, "arrow-down": 81, "arrow-up": 82,
}

var pasteKey, dash = stroke{25, command}, stroke{45, 0}

// strokes gives the keys for a text, for a phone in which the program for letters does not run. ok is false
// when it has to be pasted, whole, so that it stays together: when the American keyboard does not have
// all of it, and when iOS would change what is typed. It makes curly quotes of straight ones and one long
// dash of two short ones, and then a password or a code is wrong.
func strokes(text string) (keys []stroke, ok bool) {
	for _, r := range text {
		switch {
		case r == '"' || r == '\'' || r == '-' && len(keys) > 0 && keys[len(keys)-1] == dash:
			return nil, false
		case r == ' ':
			keys = append(keys, stroke{spaceKey, 0})
		case r > 126:
			return nil, false
		default:
			if i := strings.IndexRune(plainKeys, r); i >= 0 {
				keys = append(keys, stroke{4 + i, 0})
			} else if i := strings.IndexRune(shiftedKeys, r); i >= 0 {
				keys = append(keys, stroke{4 + i, shift})
			} else {
				return nil, false
			}
		}
	}
	return keys, true
}
