// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// What a new phone waits for, and for how long at most (#1116).
const (
	// The provider asks for its new phones every 5 seconds and gives a question 8 seconds. An empty answer comes this
	// late, so a question is always open and a new phone answers it at once. No provider needs an update for that.
	newPhoneHold = 6 * time.Second
	// The provider lets the phone in before the phone hears where to knock, so its first word is not lost.
	letInHold = 1500 * time.Millisecond
	// The answer for the second key goes the same way, but without it the connection has none. So it gets more time,
	// also when the provider is just between two questions.
	secondKeyHold = 3 * time.Second
)

// bell tells whoever waits for an ID, inside this process. With several replicas a ring can be missed: every wait has
// an end, and after it the answer comes from the database as before.
type bell struct {
	mu      sync.Mutex
	waiting map[uuid.UUID]map[chan struct{}]struct{}
}

func newBell() *bell { return &bell{waiting: map[uuid.UUID]map[chan struct{}]struct{}{}} }

// listen returns a channel that closes at the next ring for id. Call stop when nobody waits for it any more.
func (b *bell) listen(id uuid.UUID) (rung <-chan struct{}, stop func()) {
	c := make(chan struct{})
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.waiting[id] == nil {
		b.waiting[id] = map[chan struct{}]struct{}{}
	}
	b.waiting[id][c] = struct{}{}
	return c, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.waiting[id], c)
		if len(b.waiting[id]) == 0 {
			delete(b.waiting, id)
		}
	}
}

// ring wakes everybody who waits for id, and says whether there was somebody.
func (b *bell) ring(id uuid.UUID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	all := b.waiting[id]
	delete(b.waiting, id)
	for c := range all {
		close(c)
	}
	return len(all) > 0
}

// wait says whether the bell rang within the time. It also ends when the caller goes or the service is told to stop.
func wait(ctx context.Context, rung <-chan struct{}, most time.Duration) bool {
	ctx, cancel := server.UntilStop(ctx)
	defer cancel()
	late := time.NewTimer(most)
	defer late.Stop()
	select {
	case <-rung:
		return true
	case <-late.C:
	case <-ctx.Done():
	}
	return false
}
