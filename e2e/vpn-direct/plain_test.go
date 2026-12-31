package vpndirect

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/inside"
	"github.com/iogrid/iogrid/vpn/way"
)

// The same line without a VPN, to compare with. The home's program stands aside meanwhile: its network is taken over.

// bare measures a small packet there and back.
func (p *ends) bare(t *testing.T, n int) time.Duration {
	t.Helper()
	s := p.open(0)
	defer func() { _ = s.Close() }()
	old := p.home.taker
	defer p.home.take(old)
	p.home.take(func(from, to netip.AddrPort, data []byte) { _ = p.home.leaves(to.Port(), from, data) })
	// The router in front of the home knows this port after a first packet from there.
	at := make(chan netip.AddrPort, 1)
	probe := p.home.w.outside()
	p.home.w.owners[probe] = func(from, _ netip.AddrPort, _ []byte) { at <- from }
	_ = p.home.leaves(9, netip.AddrPortFrom(probe, 1), []byte("x"))
	home := there{<-at}
	b := make([]byte, 200)
	var all []time.Duration
	for range n {
		began := time.Now()
		if err := p.network().leaves(s.port, home.AddrPort, make([]byte, 150)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ReadFrom(b); err != nil {
			t.Fatal(err)
		}
		all = append(all, time.Since(began))
		time.Sleep(5 * time.Millisecond)
	}
	return median(all)
}

// plain loads n bytes with an ordinary TCP (gVisor's, with selective acknowledgements) on both ends of the line.
func (p *ends) plain(t *testing.T, n int64) time.Duration {
	t.Helper()
	stack := func(own, other netip.Addr) *inside.Net {
		s, err := inside.New(own, other, way.MTU)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	a, b := stack(way.Device, way.Home), stack(way.Home, way.Device)
	l, err := b.Listen(80)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		serves(c)
	}()
	up, down := p.first.up, p.first.down
	pass := func(from, to *inside.Net, line *pipe) {
		into, sizes := make([][]byte, 1), make([]int, 1)
		into[0] = make([]byte, 2048)
		for {
			if _, err := from.Read(into, sizes, 0); err != nil {
				return
			}
			data := append([]byte(nil), into[0][:sizes[0]]...)
			line.push(p.home.w, len(data)+60, func() { _, _ = to.Write([][]byte{data}, 0) })
		}
	}
	go pass(a, b, &pipe{delay: up.delay * 2, rate: up.rate, loss: up.loss, queue: up.queue})
	go pass(b, a, &pipe{delay: down.delay * 2, rate: down.rate, loss: down.loss, queue: down.queue})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	began := time.Now()
	c, err := a.DialContext(ctx, "tcp", way.Home.String()+":80")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := io.WriteString(c, fmt.Sprintf("quick %d\n", n)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(io.Discard, c, n); err != nil {
		t.Fatal(err)
	}
	return time.Since(began)
}
