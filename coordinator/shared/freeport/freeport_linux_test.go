package freeport

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

// Two services of one test once got the same port.
func TestNoAddressTwice(t *testing.T) {
	got := map[string]bool{}
	for range 300 {
		addr := Addr(t)
		if got[addr] {
			t.Fatalf("%s twice", addr)
		}
		got[addr] = true
	}
}

// Others ask the kernel for any port while it has only this one to give: one wants to
// listen, one to connect. Before the program starts, while it is down between two
// starts, and after it, they must go away empty.
func TestNobodyElseGetsThePort(t *testing.T) {
	addr := Addr(t)
	if errors.Is(listenWithin(t, addr), syscall.ENOPROTOOPT) {
		t.Skip("this needs Linux 6.3 or newer")
	}
	nobody := func(when string) {
		t.Helper()
		if err := listenWithin(t, addr); !errors.Is(err, syscall.EADDRINUSE) {
			t.Errorf("%s a listener asks for any port and gets: %v", when, err)
		}
		if err := connectWithin(t, addr); !errors.Is(err, syscall.EADDRNOTAVAIL) {
			t.Errorf("%s a connection asks for any port and gets: %v", when, err)
		}
	}
	nobody("before the start")
	for range 2 {
		program, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatalf("the program itself cannot listen: %v", err)
		}
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
		_ = program.Close()
		nobody("after a stop")
	}
	if _, err := net.DialTimeout("tcp", addr, 5*time.Second); !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("a connection to a program that is not there: %v", err)
	}

	// The same two get a port that was only asked for and closed again, so they do
	// prove something. Another program of this machine may be faster, but not always.
	var lost error
	for range 5 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_ = l.Close()
		lost = errors.Join(listenWithin(t, l.Addr().String()), connectWithin(t, l.Addr().String()))
		if lost == nil {
			return
		}
	}
	t.Errorf("a port that nobody holds: %v", lost)
}

// listenWithin listens on port 0, and connectWithin connects to somewhere, on a
// socket for which the kernel has no port but the one of addr.
func listenWithin(t *testing.T, addr string) error {
	t.Helper()
	l, err := (&net.ListenConfig{Control: only(t, addr)}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err == nil {
		_ = l.Close()
	}
	return err
}

func connectWithin(t *testing.T, addr string) error {
	t.Helper()
	somewhere, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = somewhere.Close() }()
	c, err := (&net.Dialer{Control: only(t, addr), Timeout: 5 * time.Second}).Dial("tcp", somewhere.Addr().String())
	if err == nil {
		_ = c.Close()
	}
	return err
}

func only(t *testing.T, addr string) func(network, address string, c syscall.RawConn) error {
	t.Helper()
	const ipLocalPortRange = 51 // ip(7), since Linux 6.3
	a, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	return func(_, _ string, c syscall.RawConn) (err error) {
		if ctl := c.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipLocalPortRange, a.Port<<16|a.Port)
		}); ctl != nil {
			return ctl
		}
		return err
	}
}
