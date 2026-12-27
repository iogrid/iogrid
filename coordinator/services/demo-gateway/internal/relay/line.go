package relay

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// What may wait for one visitor. A picture that is older than a second is of no use to
// somebody who touches things.
const (
	lineMessages = 90
	lineBytes    = 2 << 20
	lineShorts   = 64
	// longest is how long a picture may wait behind a key frame at the most.
	longest = 3
)

type item struct {
	data    []byte
	picture bool // of the film
	key     bool // and one that can be shown without others
	still   bool // an answer with a picture in it
	at      time.Time
}

// line is what waits for a visitor. Putting something in never blocks, so a slow visitor
// never slows the device down: he misses pictures up to the next key frame.
type line struct {
	oldest time.Duration // that a picture may wait
	// behind is how long the last key frame has taken, or takes already, when pictures may still wait because of it. A narrow line needs a
	// second and more for one. Whoever dropped what waits meanwhile would need another key frame, and after that one the next, for ever.
	behind func() time.Duration

	mu      sync.Mutex
	items   []item
	bytes   int  // of pictures
	shorts  int  // number of short messages
	needKey bool // the next picture must be one that can be shown without others
	close   websocket.StatusCode
	more    chan struct{} // has something when there is something to take
}

func newLine(oldest time.Duration) *line {
	return &line{oldest: oldest, needKey: true, more: make(chan struct{}, 1)}
}

// waitsFor says who knows how long a key frame takes.
func (l *line) waitsFor(behind func() time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.behind = behind
}

func (l *line) empty() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bytes == 0
}

// picture puts one in. dropped is how many were dropped for it, itself included. ask: the
// visitor cannot go on without a key frame.
func (l *line) picture(p *wire.Picture) (dropped int, ask bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.close != 0 {
		return 0, false
	}
	now := time.Now()
	if p.Key {
		dropped = l.dropPictures()
	} else {
		if !l.needKey && (len(l.items) >= lineMessages || l.bytes+len(p.Out) > lineBytes || l.waitsSince(now) > l.may()) {
			dropped = l.dropPictures()
			l.needKey = true
		}
		if l.needKey {
			return dropped + 1, true
		}
	}
	l.needKey = false
	l.items = append(l.items, item{data: p.Out, picture: true, key: p.Key, at: now})
	l.bytes += len(p.Out)
	l.wake()
	return dropped, false
}

// may is how long a picture may wait now: twice as long as the key frame before it needs, because the pictures that have waited for that one
// go out after it, and get smaller only by and by.
func (l *line) may() time.Duration {
	if l.behind == nil {
		return l.oldest
	}
	return max(l.oldest, min(2*l.behind(), 2*longest*l.oldest))
}

// short puts a short message in. It is never dropped; false means that the visitor takes
// nothing at all. fresh: the pictures before it are worth nothing, and after it comes a
// key frame (a new size or codec).
func (l *line) short(data []byte, fresh bool) bool { return l.put(item{data: data}, fresh) }

// still puts an answer with a picture in, in its order between the short messages: it is as little dropped as one of those. There is one for
// each question, and the next question comes after it.
func (l *line) still(data []byte) bool { return l.put(item{data: data, still: true}, false) }

func (l *line) put(it item, fresh bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.close != 0 {
		return true
	}
	if l.shorts == lineShorts {
		return false
	}
	if fresh {
		l.dropPictures()
		l.needKey = true
	}
	l.items = append(l.items, it)
	l.shorts++
	l.wake()
	return true
}

// rest: the pictures go another way now. The next one here has to be a key frame.
func (l *line) rest() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dropPictures()
	l.needKey = true
}

// end lets the short messages go out, then closes with the code. The first code counts.
func (l *line) end(code websocket.StatusCode) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.close == 0 {
		l.dropPictures()
		l.close = code
		l.wake()
	}
}

// next waits for something to send. code is not 0 at the end.
func (l *line) next(ctx context.Context) (it item, code websocket.StatusCode, err error) {
	for {
		l.mu.Lock()
		if len(l.items) > 0 {
			it = l.items[0]
			l.items[0] = item{}
			l.items = l.items[1:]
			if it.picture {
				l.bytes -= len(it.data)
			} else {
				l.shorts--
			}
			l.wake()
			l.mu.Unlock()
			return it, 0, nil
		}
		l.items, code = nil, l.close
		l.mu.Unlock()
		if code != 0 {
			return it, code, nil
		}
		select {
		case <-l.more:
		case <-ctx.Done():
			return it, 0, ctx.Err()
		}
	}
}

func (l *line) dropPictures() (n int) {
	kept := l.items[:0]
	for _, it := range l.items {
		if it.picture {
			n++
		} else {
			kept = append(kept, it)
		}
	}
	clear(l.items[len(kept):])
	l.items, l.bytes = kept, 0
	return n
}

func (l *line) waitsSince(now time.Time) time.Duration {
	for _, it := range l.items {
		if it.picture {
			return now.Sub(it.at)
		}
	}
	return 0
}

func (l *line) wake() {
	select {
	case l.more <- struct{}{}:
	default:
	}
}
