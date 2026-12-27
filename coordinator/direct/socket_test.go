package direct

import (
	"net"
	"testing"
	"time"
)

// One real socket sends to a home by both kinds of addresses, under the one address that a connection keeps.
func TestAHomeMovesUnderAConnection(t *testing.T) {
	s, err := listen(nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	address := madeUp(7)
	at := s.home(address)
	if n, err := s.quic.Conn.WriteTo([]byte("nowhere"), address); n != 7 || err != nil {
		t.Fatalf("before there is a way: %d %v", n, err)
	}
	for _, here := range []string{"127.0.0.1:0", "[::1]:0"} {
		home, err := net.ListenPacket("udp", here) //nolint:noctx // ours
		if err != nil {
			t.Logf("NOT RUN: %s: %v", here, err)
			continue
		}
		at.Store(home.LocalAddr().(*net.UDPAddr))
		if _, err := s.quic.Conn.WriteTo([]byte("hello"), address); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 100)
		_ = home.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, from, err := home.ReadFrom(b)
		if err != nil || string(b[:n]) != "hello" || from.(*net.UDPAddr).Port != s.udp.LocalAddr().(*net.UDPAddr).Port {
			t.Errorf("%s: %q from %v, %v", here, b[:n], from, err)
		}
		_ = home.Close()
	}
	s.forget(address)
	if s.to(address) != nil {
		t.Error("it is not forgotten")
	}
}

// Who stays hidden has no port that a network reaches.
func TestAHiddenSocketIsReachedFromHereOnly(t *testing.T) {
	s, err := listen(nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if at := s.udp.LocalAddr().(*net.UDPAddr); !at.IP.IsLoopback() {
		t.Error(at)
	}
}
