package relay

import (
	"context"
	"time"

	"github.com/coder/websocket"
)

// onTheWay is how many bytes may be sent behind a ping that is not answered yet.
const onTheWay = 256 << 10

// paced writes to a visitor no faster than he takes it. A write returns when the bytes are
// in a buffer, and the buffers between here and a browser hold megabytes: on a slow line
// that is half a minute of old pictures. So a ping goes behind a picture, and once it has
// been on the way for a second, or many bytes are behind it, the next one waits for the
// answer. A browser answers by itself, in the order in which it reads.
type paced struct {
	conn   *websocket.Conn
	second time.Duration

	answer chan struct{} // closed with the answer; nil when no ping is on the way
	asked  time.Time
	bytes  int // since then
}

// ready waits until the visitor has taken enough of what was sent. After an error he takes
// nothing any more.
func (p *paced) ready(ctx context.Context) error {
	if p.answer == nil {
		return nil
	}
	select { // first, because the time below can be over although he answered long ago
	case <-p.answer:
		p.answer = nil
		return nil
	default:
	}
	if p.bytes < onTheWay && time.Since(p.asked) < p.second {
		return nil
	}
	limit, cancel := context.WithDeadline(ctx, p.asked.Add(viewerTakes*p.second))
	defer cancel()
	select {
	case <-p.answer:
		p.answer = nil
		return nil
	case <-limit.Done():
		return limit.Err()
	}
}

// write sends one message, within the time that a visitor has for it.
func (p *paced) write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	limit, cancel := context.WithTimeout(ctx, viewerTakes*p.second)
	defer cancel()
	if err := p.conn.Write(limit, kind, data); err != nil {
		return err
	}
	p.bytes += len(data)
	if p.answer == nil && kind == websocket.MessageBinary {
		answer := make(chan struct{})
		p.answer, p.asked, p.bytes = answer, time.Now(), 0
		go func() {
			if p.conn.Ping(ctx) == nil {
				close(answer)
			}
		}()
	}
	return nil
}
