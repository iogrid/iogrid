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
	// apart is the least time between two pings, when only little is between them.
	apart  = 25 * time.Millisecond
	little = 4 << 10
	// room is how long a picture may wait for those before it. More would be a queue of pictures that are old when he sees them.
	room = 120 * time.Millisecond
	// memory is how long the quickest answer counts; the last two of them do. A line can get a longer way.
	memory = 5 * time.Second
	// some is how many bytes a picture has at least that says how much the line carries.
	some = 3000
)

// paced writes to a visitor no faster than he takes it. A write returns when the bytes are
// in a buffer, and the buffers between here and a browser hold megabytes: on a slow line
// that is half a minute of old pictures. So a ping goes behind each picture. A browser answers by itself, in the
// order in which it reads, and the answer about one picture says when the next one can begin to come. Once a picture
// has waited for that longer than the line explains, or many bytes are not taken yet, no other one follows.
type paced struct {
	conn   *websocket.Conn
	second time.Duration
	heard  func(answer) // each answer, if somebody wants to know them

	mu    sync.Mutex
	marks []mark        // the pings that have no answer yet, the oldest first
	sent  int64         // bytes, since the beginning
	taken int64         // of them, that he has for sure
	news  chan struct{} // an answer has come
	last  time.Time     // when the last one came
	base  shortest      // what an answer takes when nothing is in its way
	wide  [2]float64    // bytes a second that the line has carried, the most of this memory and of the one before
	since time.Time     // this memory
	key   mark          // the last key frame
	slow  time.Duration // that it has taken
}

// mark is a ping behind so many bytes.
type mark struct {
	at   time.Time // when the picture in front of it was given to the connection
	sent int64
}

// answer is one to a ping.
type answer struct {
	at    time.Time
	took  time.Duration
	queue time.Duration // how long the picture had to wait for those before it
	round time.Duration // when nothing is in its way
	taken int64         // bytes, since the beginning
	open  bool          // there is none yet, and it is late already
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
	late := len(p.marks) > 1 && now.Sub(p.marks[1].at) >= may
	// Several that go out in one moment wait for each other, too. The way itself holds some.
	much := min(onTheWay, may.Seconds()*max(p.wide[0], p.wide[1]))
	if much == 0 {
		much = onTheWay
	}
	return late || float64(p.sent-p.taken) >= much, p.marks[0].at.Add(viewerTakes * p.second)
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
		case <-time.After(room * p.second / time.Second):
			p.late(time.Now())
		case <-limit.Done():
			cancel()
			return limit.Err()
		}
		cancel()
	}
}

// late says that an answer does not come, before it is there.
func (p *paced) late(now time.Time) {
	p.mu.Lock()
	if len(p.marks) < 2 || p.base.since.IsZero() {
		p.mu.Unlock()
		return
	}
	took := now.Sub(p.marks[1].at)
	a := answer{at: now, took: took, queue: took - p.base.least(), round: p.base.least(), taken: p.taken, open: true}
	p.mu.Unlock()
	if p.heard != nil {
		p.heard(a)
	}
}

// begins measures the line before there is anything on it.
func (p *paced) begins(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ping(ctx, time.Now())
}

// ping needs the lock. at is when that was sent which is in front of it.
func (p *paced) ping(ctx context.Context, at time.Time) {
	m := mark{at, p.sent}
	p.marks = append(p.marks, m)
	go func() {
		if p.conn.Ping(ctx) == nil {
			p.answered(m, time.Now())
		}
	}()
}

// keyed is after a key frame has gone out.
func (p *paced) keyed(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.key, p.slow = mark{at, p.sent}, 0
}

// behind is how long the last key frame has taken, or takes already. 0 when all that came after it has arrived, too.
func (p *paced) behind() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.taken < p.key.sent {
		return time.Since(p.key.at)
	}
	return p.slow
}

// rests is when nothing waits any more.
func (p *paced) rests() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.taken >= p.key.sent {
		p.slow = 0
	}
}

// write sends one message, within the time that a visitor has for it.
func (p *paced) write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	limit, cancel := context.WithTimeout(ctx, viewerTakes*p.second)
	defer cancel()
	at := time.Now()
	if err := p.conn.Write(limit, kind, data); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent += int64(len(data))
	if n := len(p.marks); kind != websocket.MessageBinary || n > 0 && at.Sub(p.marks[n-1].at) < apart && p.sent-p.marks[n-1].sent < little {
		return nil
	}
	p.ping(ctx, at)
	return nil
}

// answered: he has all that was sent before this ping.
func (p *paced) answered(m mark, now time.Time) {
	p.mu.Lock()
	if len(p.marks) == 0 || m.sent < p.marks[0].sent { // a later answer was faster to be here
		p.mu.Unlock()
		return
	}
	for len(p.marks) > 0 && p.marks[0].sent <= m.sent {
		p.marks = p.marks[1:]
	}
	a := p.reads(m, now)
	p.mu.Unlock()
	select {
	case p.news <- struct{}{}:
	default:
	}
	if p.heard != nil {
		p.heard(a)
	}
}

// reads says what an answer means. It needs the lock.
func (p *paced) reads(m mark, now time.Time) answer {
	a := answer{at: now, took: now.Sub(m.at), taken: m.sent}
	size := m.sent - p.taken
	if !p.last.IsZero() && !p.base.since.IsZero() {
		// The one before had come through a way back earlier than its answer was here.
		a.queue = max(0, p.last.Add(-p.base.least()).Sub(m.at))
	}
	if now.Sub(p.since) >= memory {
		p.since, p.wide = now, [2]float64{0, p.wide[0]}
	}
	if long := now.Sub(p.last); a.queue > 0 && size >= some && long > 0 {
		p.wide[0] = max(p.wide[0], float64(size)/long.Seconds())
	}
	itself := time.Duration(0)
	if wide := max(p.wide[0], p.wide[1]); wide > 0 {
		itself = time.Duration(float64(size) / wide * float64(time.Second))
	}
	a.round = p.base.with(now, max(a.took-itself, time.Millisecond))
	if p.taken < p.key.sent && m.sent >= p.key.sent {
		p.slow = now.Sub(p.key.at)
	}
	p.last, p.taken = now, m.sent
	return a
}
