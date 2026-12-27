package pretend

import (
	"io"
	"net"
	"sync"
	"time"
)

// What lies in the machines between a server and the narrow place: the sockets of our entry take megabytes, a browser's a little.
const (
	holdsDown = 1 << 20
	holdsUp   = 64 << 10
)

// Edge takes the visitor's connections at listener, and leads each over the line to the server.
func (l *Line) Edge(listener net.Listener, server string) {
	for {
		his, err := listener.Accept()
		if err != nil {
			return
		}
		go l.leads(his, server)
	}
}

func (l *Line) leads(his net.Conn, server string) {
	defer func() { _ = his.Close() }()
	time.Sleep(2 * l.round()) // what a real one needs to stand: TCP, then TLS 1.3
	ours, err := net.Dial("tcp", server)
	if err != nil {
		return
	}
	defer func() { _ = ours.Close() }()
	first, _ := l.now()
	var both sync.WaitGroup
	both.Go(func() { l.copies(his, ours, &l.down, holdsDown, first) })
	both.Go(func() { l.copies(ours, his, &l.up, holdsUp, first) })
	both.Wait()
}

// copies goes on until one of the two ends. After a Change it lets nothing through any more, and ends nothing.
func (l *Line) copies(to, from net.Conn, p *pipe, holds int, first int) {
	var (
		mu      sync.Mutex
		room    = sync.NewCond(&mu)
		waiting int
		ended   bool
	)
	segments, way := make(chan []byte, holds/segment+1), newRow()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		defer close(way.all)
		var (
			last time.Time
			its  talk
		)
		for s := range segments {
			for {
				at, wait := its.takes(p, len(s), time.Now(), l.round())
				if wait > 0 {
					time.Sleep(wait)
					continue
				}
				if at.Before(last) { // in its order
					at = last
				}
				last = at
				break
			}
			way.all <- thing{last, func() {
				if now, _ := l.now(); now == first {
					if _, err := to.Write(s); err != nil {
						_ = from.Close()
					}
				}
			}}
			mu.Lock()
			waiting -= len(s)
			room.Signal()
			mu.Unlock()
		}
		way.all <- thing{last, func() {
			if now, _ := l.now(); now == first || ended {
				_ = to.Close()
			}
		}}
	}()
	for {
		s := make([]byte, segment)
		n, err := from.Read(s)
		if n > 0 {
			mu.Lock()
			for waiting > holds {
				room.Wait()
			}
			waiting += n
			mu.Unlock()
			segments <- s[:n]
		}
		if err != nil {
			mu.Lock()
			ended = err != io.EOF
			mu.Unlock()
			break
		}
	}
	close(segments)
	<-sent
}
