package computer

import (
	"errors"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

// paper is a card that nobody has.
type paper struct {
	tun.Device
	out, in chan []byte // what the computer sends, and what comes in to it
	end     chan struct{}
	once    sync.Once
}

func (p *paper) Read(into [][]byte, sizes []int, offset int) (int, error) {
	select {
	case b := <-p.out:
		sizes[0] = copy(into[0][offset:], b)
		return 1, nil
	case <-p.end:
		return 0, os.ErrClosed
	}
}

func (p *paper) Write(all [][]byte, offset int) (int, error) {
	for _, b := range all {
		p.in <- append([]byte(nil), b[offset:]...)
	}
	return len(all), nil
}

func (p *paper) Close() error {
	p.once.Do(func() { close(p.end) })
	return nil
}

// packetTo is the head of a packet of IPv4 to this address.
func packetTo(to netip.Addr) []byte {
	b := make([]byte, 16+20)
	b[16] = 0x45
	ip := to.As4()
	copy(b[16+16:], ip[:])
	return b
}

func TestOneCardForAllTunnels(t *testing.T) {
	card := &paper{out: make(chan []byte), in: make(chan []byte, 9), end: make(chan struct{})}
	s := share(card)
	own := netip.MustParseAddr("10.66.0.9")
	// Both exits give the same address.
	first, second := s.join(own, 1), s.join(own, 2)

	type read struct {
		text string
		err  error
	}
	reads := func(p *plug) <-chan read {
		c := make(chan read, 9)
		go func() {
			for {
				b, sizes := make([]byte, 100), []int{0}
				_, err := p.Read([][]byte{b}, sizes, 16)
				c <- read{string(b[16 : 16+sizes[0]]), err}
				if err != nil {
					return
				}
			}
		}()
		return c
	}
	ones, twos := reads(first), reads(second)
	comesIn := func(p *plug, to string) bool {
		t.Helper()
		if n, err := p.Write([][]byte{packetTo(netip.MustParseAddr(to))}, 16); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		select {
		case <-card.in:
			return true
		default:
			return false
		}
	}

	card.out <- []byte("nobody has it")
	card.out <- nil // it is taken only when the one before has been dealt with
	if s.has(1) || s.has(2) || comesIn(first, "10.66.0.9") {
		t.Error("something passes before anybody has the card")
	}
	if !s.give(1) || !s.has(1) {
		t.Fatal("the first one does not get it")
	}
	card.out <- []byte("a")
	if got := <-ones; got.text != "a" {
		t.Error("the first one reads ", got)
	}
	if !comesIn(first, "10.66.0.9") || comesIn(first, "192.168.1.1") || comesIn(second, "10.66.0.9") {
		t.Error("what comes in is not for the one that has it alone")
	}
	if !s.give(2) || s.has(1) {
		t.Fatal("the second one does not take over")
	}
	card.out <- []byte("b")
	if got := <-twos; got.text != "b" {
		t.Error("the second one reads ", got)
	}
	if comesIn(first, "10.66.0.9") || !comesIn(second, "10.66.0.9") {
		t.Error("what comes in is not for the second one alone")
	}

	if n := s.in.Load(); n != 2 {
		t.Error("the card was given 2 packets, and counted ", n)
	}

	// The first one ends, and the card stays.
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if got := <-ones; !errors.Is(got.err, os.ErrClosed) {
		t.Error("the first one goes on reading: ", got)
	}
	if _, isOpen := <-first.Events(); isOpen {
		t.Error("the first one goes on")
	}
	card.out <- []byte("c")
	if got := <-twos; got.text != "c" {
		t.Error("the second one reads ", got)
	}
	// One that does not read holds nobody up when it ends.
	third := s.join(own, 3)
	s.give(3)
	for range cap(third.came) + 1 {
		card.out <- []byte("d")
	}
	done := make(chan error)
	go func() { done <- third.Close() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it does not end")
	}
	if s.has(3) || s.give(3) {
		t.Error("one that has ended has the card")
	}
	// It stays without any of them, and takes them with it when it goes.
	_, _ = second.Close(), second.Close()
	card.out <- []byte("nobody has it")
	fourth := reads(s.join(own, 4))
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if got := <-fourth; !errors.Is(got.err, os.ErrClosed) {
		t.Error("the fourth one goes on reading: ", got)
	}
	if s.join(own, 4) != nil {
		t.Error("another one on a card that is gone")
	}
}

// Somebody takes the card away: the tunnels end, and the engine sees it.
func TestTheCardGoes(t *testing.T) {
	card := &paper{out: make(chan []byte), in: make(chan []byte, 9), end: make(chan struct{})}
	s := share(card)
	p := s.join(netip.MustParseAddr("10.66.0.9"), 1)
	s.give(1)
	_ = card.Close()
	if _, err := p.Read([][]byte{make([]byte, 100)}, []int{0}, 0); !errors.Is(err, os.ErrClosed) {
		t.Error(err)
	}
	if err := p.Close(); err != nil {
		t.Error(err)
	}
}

func TestACardThatHasGoneSaysWhy(t *testing.T) {
	card := &paper{out: make(chan []byte), end: make(chan struct{})}
	s := share(card)
	if s.hasGone() {
		t.Error("it has gone at once")
	}
	_ = card.Close()
	<-s.end
	if s.join(netip.Addr{}, 1) != nil {
		t.Error("it is given to one more tunnel")
	}
	if err := s.Close(); !errors.Is(err, os.ErrClosed) {
		t.Error("it does not say why it has gone: ", err)
	}
}
