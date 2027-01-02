package computer

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"

	"golang.zx2c4.com/wireguard/tun"
)

// shared is one card for all tunnels. Windows refuses an address that another card has already, and two computers of the
// network may give us the same one. So the next tunnel is tried with a plug of its own, through which nothing passes, and
// then takes the card over in one moment. The card stays until Close.
type shared struct {
	tun.Device
	now atomic.Pointer[plug] // whose packets these are
	in  atomic.Uint64        // how many packets it was given for this computer
	end chan struct{}        // the card is gone
	why error                // and this is why, as soon as it is

	mu    sync.Mutex
	plugs map[*plug]bool
}

func share(card tun.Device) *shared {
	s := &shared{Device: card, end: make(chan struct{}), plugs: map[*plug]bool{}}
	go s.pump()
	return s
}

// pump hands over what this computer sends.
func (s *shared) pump() {
	defer close(s.end)
	sizes := []int{0}
	for {
		b := packets.Get().(*[]byte)
		*b = (*b)[:cap(*b)]
		_, err := s.Device.Read([][]byte{*b}, sizes, 0)
		if err != nil {
			s.why = err
			return
		}
		*b = (*b)[:sizes[0]]
		if p := s.now.Load(); p != nil && len(*b) > 0 {
			select {
			case p.came <- b:
				continue
			case <-p.ended:
			}
		}
		packets.Put(b)
	}
}

// hasGone: somebody else has taken the card away.
func (s *shared) hasGone() bool {
	select {
	case <-s.end:
		return true
	default:
		return false
	}
}

// Close ends the card, and with it all its plugs.
func (s *shared) Close() error {
	var early error
	if s.hasGone() {
		early = fmt.Errorf("the card of the tunnel had gone already: %w", s.why)
	}
	err := s.Device.Close()
	<-s.end
	return errors.Join(early, err)
}

// join gives one more plug for the card, or nil when the card has gone.
func (s *shared) join(own netip.Addr, turn int) *plug {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasGone() {
		return nil
	}
	p := &plug{shared: s, own: own, turn: turn, came: make(chan *[]byte, 256), ended: make(chan struct{}), events: make(chan tun.Event)}
	s.plugs[p] = true
	return p
}

// give lets this tunnel have the card, and no other. 0 is none.
func (s *shared) give(turn int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.plugs {
		if p.turn == turn {
			s.now.Store(p)
			return true
		}
	}
	s.now.Store(nil)
	return false
}

// has: this tunnel has the card.
func (s *shared) has(turn int) bool {
	p := s.now.Load()
	return p != nil && p.turn == turn
}

// plug is the card for one tunnel.
type plug struct {
	*shared
	own    netip.Addr
	turn   int
	came   chan *[]byte
	events chan tun.Event
	ended  chan struct{}
	once   sync.Once
}

func (p *plug) Events() <-chan tun.Event { return p.events }
func (p *plug) BatchSize() int           { return 1 }

func (p *plug) Read(into [][]byte, sizes []int, offset int) (int, error) {
	select {
	case <-p.ended:
		return 0, os.ErrClosed
	case <-p.shared.end:
		return 0, os.ErrClosed
	case b := <-p.came:
		sizes[0] = copy(into[0][offset:], *b)
		packets.Put(b)
		return 1, nil
	}
}

// Write takes only what is for the address of this tunnel. At the other end is somebody's computer, and what is behind
// this one, like a virtual machine, is none of its business.
func (p *plug) Write(all [][]byte, offset int) (int, error) {
	if p.now.Load() != p {
		return len(all), nil
	}
	for _, b := range all {
		if ip := b[offset:]; len(ip) < 20 || ip[0]>>4 != 4 || netip.AddrFrom4([4]byte(ip[16:20])) != p.own {
			continue
		}
		p.in.Add(1)
		if _, err := p.Device.Write([][]byte{b}, offset); err != nil {
			return 0, err
		}
	}
	return len(all), nil
}

// Close ends this one, and leaves the card.
func (p *plug) Close() error {
	p.once.Do(func() {
		p.now.CompareAndSwap(p, nil)
		close(p.ended)
		close(p.events)
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.plugs, p)
	})
	return nil
}
