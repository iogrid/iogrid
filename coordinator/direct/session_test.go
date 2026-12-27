package direct

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// alone is an end without our service, on this computer only.
func alone(t *testing.T) *End {
	e, err := New(Config{Listen: func() (net.PacketConn, error) { return net.ListenPacket("udp4", "127.0.0.1:0") }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.socket.close)
	return e
}

// counter counts what a session says to its home.
type counter struct {
	mu   sync.Mutex
	kind map[string]int
}

func (s *counter) Say(m Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kind[m.Kind]++
}
func (s *counter) Carry(byte, []byte) {}

func (s *counter) count(kind string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kind[kind]
}

func (e *End) sessionWith(link Link) *Session {
	k := &kept{cert: e.key.Cert(), looks: &Limit{Most: LooksAtOnce, Every: LookEvery}}
	k.tally = &tally{end: e, home: k.cert}
	s := e.newSession(k, false)
	s.relay.link.Store(&linked{Link: link, slot: 1})
	return s
}

// A first greeting that comes to nothing ends the session, and the next one begins.
func TestAGreetingThatFails(t *testing.T) {
	t.Parallel()
	s := alone(t).sessionWith(&counter{kind: map[string]int{}})
	_ = s.relay.Close() // so it fails at once
	done := make(chan error, 1)
	go func() { done <- s.run(t.Context()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("it was no failure")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session never ends")
	}
}

// A home names as many addresses as it likes. So many are asked.
func TestAHomeWithManyAddresses(t *testing.T) {
	t.Parallel()
	r, err := alone(t).newRound(t.Context(), 1, func(Message) {}, make(chan event, 8))
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	for n := range 500 {
		r.hear(Message{Kind: At, Round: 1, Candidate: fmt.Sprintf("candidate:1 1 udp 2130706431 192.0.2.%d %d typ host", n%250, 1000+n)})
	}
	time.Sleep(100 * time.Millisecond) // the library takes them one by one
	if all, err := r.agent.GetRemoteCandidates(); err != nil || len(all) != MostAddresses {
		t.Errorf("%d addresses, %v", len(all), err)
	}
}

// A home that says all the time that it has moved does not make this end look all the time.
func TestAHomeThatMovesAllTheTime(t *testing.T) {
	t.Parallel()
	heard := &counter{kind: map[string]int{}}
	s := alone(t).sessionWith(heard)
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	go func() {
		for ctx.Err() == nil {
			s.hear(Message{Kind: Again})
			time.Sleep(2 * time.Millisecond)
		}
	}()
	_ = s.run(ctx)
	if n := heard.count(Try); n < 2 || n > LooksAtOnce+1 {
		t.Errorf("%d looks", n)
	}
}

func TestSoManyAtOnceAndThenOneByOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := Limit{Most: 3, Every: time.Second}
		taken := func() (n int) {
			for range 100 {
				if l.Take() {
					n++
				}
			}
			return n
		}
		for _, step := range []struct {
			after time.Duration
			want  int
		}{{0, 3}, {time.Second - 1, 0}, {1, 1}, {2 * time.Second, 2}, {time.Hour, 3}, {500 * time.Millisecond, 0}, {500 * time.Millisecond, 1}} {
			time.Sleep(step.after)
			if got := taken(); got != step.want {
				t.Errorf("%d after %s, not %d", got, step.after, step.want)
			}
		}
	})
}
