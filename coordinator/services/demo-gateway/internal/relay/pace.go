package relay

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// onTheWay is how many bytes may be sent that he has not taken yet.
	onTheWay = 256 << 10
	// apart is the least time between two pings.
	apart = 25 * time.Millisecond
	// room is how much longer than the quickest one an answer may take. More would be a queue of pictures that are old when he sees them.
	room = 120 * time.Millisecond
	// memory is how long the quickest answer counts; the last two of them do. A line can get a longer way.
	memory = 5 * time.Second
)

// paced writes to a visitor no faster than he takes it. A write returns when the bytes are
// in a buffer, and the buffers between here and a browser hold megabytes: on a slow line
// that is half a minute of old pictures. So a ping goes behind the pictures, and once one has been on
// the way for longer than the line explains, or many bytes are not taken yet, the next one waits for the
// answer. A browser answers by itself, in the order in which it reads.
type paced struct {
	conn   *websocket.Conn
	second time.Duration
	heard  func(answer) // each answer, if somebody wants to know them

	mu    sync.Mutex
	marks []mark        // the pings that have no answer yet, the oldest first
	sent  int64         // bytes, since the beginning
	taken int64         // of them, that he has for sure
	news  chan struct{} // an answer has come
	base  shortest
}

// mark is a ping behind so many bytes.
type mark struct {
	at   time.Time
	sent int64
}

// answer is one to a ping.
type answer struct {
	at    time.Time
	took  time.Duration
	queue time.Duration // how much of that is more than the line explains
	taken int64         // bytes, since the beginning
}

// shortest remembers the least of all times of the last two memories.
type shortest struct {
	since       time.Time
	now, before time.Duration
}

func (s *shortest) with(at time.Time, took time.Duration) time.Duration {
	switch {
	case s.since.IsZero():
		s.since, s.now, s.before = at, took, took
	case at.Sub(s.since) >= memory:
		s.since, s.before, s.now = at, s.now, took
	}
	s.now = min(s.now, took)
	return s.least()
}

func (s *shortest) least() time.Duration { return min(s.now, s.before) }

func newPaced(conn *websocket.Conn, second time.Duration, heard func(answer)) *paced {
	return &paced{conn: conn, second: second, heard: heard, news: make(chan struct{}, 1)}
}

// full says whether the next message has to wait, and until when at the longest: then he takes nothing any more. Or it says when to look again.
func (p *paced) full(now time.Time) (wait bool, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.marks) == 0 {
		return false, until
	}
	may := p.second
	if !p.base.since.IsZero() {
		may = min(may, p.base.least()+room*p.second/time.Second)
	}
	first := p.marks[0].at
	return p.sent-p.taken >= onTheWay || now.Sub(first) >= may, first.Add(viewerTakes * p.second)
}

// ready waits until the visitor has taken enough of what was sent. After an error he takes nothing any more.
func (p *paced) ready(ctx context.Context) error {
	for {
		wait, until := p.full(time.Now())
		if !wait {
			return nil
		}
		limit, cancel := context.WithDeadline(ctx, until)
		select {
		case <-p.news:
			cancel()
		case <-limit.Done():
			cancel()
			return limit.Err()
		}
	}
}

// write sends one message, within the time that a visitor has for it.
func (p *paced) write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	limit, cancel := context.WithTimeout(ctx, viewerTakes*p.second)
	defer cancel()
	if err := p.conn.Write(limit, kind, data); err != nil {
		return err
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent += int64(len(data))
	if n := len(p.marks); kind != websocket.MessageBinary || n > 0 && now.Sub(p.marks[n-1].at) < apart {
		return nil
	}
	m := mark{now, p.sent}
	p.marks = append(p.marks, m)
	go func() {
		if p.conn.Ping(ctx) == nil {
			p.answered(m, time.Now())
		}
	}()
	return nil
}

// answered: he has all that was sent before this ping.
func (p *paced) answered(m mark, now time.Time) {
	p.mu.Lock()
	for len(p.marks) > 0 && p.marks[0].sent <= m.sent {
		p.marks = p.marks[1:]
	}
	p.taken = max(p.taken, m.sent)
	took := now.Sub(m.at)
	a := answer{at: now, took: took, queue: took - p.base.with(now, took), taken: p.taken}
	p.mu.Unlock()
	select {
	case p.news <- struct{}{}:
	default:
	}
	if p.heard != nil {
		p.heard(a)
	}
}
