package main

import (
	"net"
	"testing"
	"time"
)

// fakeSTUN answers BINDING REQUESTs on a loopback port, or stays silent.
func fakeSTUN(t *testing.T, answer bool) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if answer && n == 20 && buf[0] == 0x00 && buf[1] == 0x01 {
				buf[0] = 0x01 // binding success, same cookie and transaction ID
				_, _ = pc.WriteTo(buf[:n], from)
			}
		}
	}()
	return pc.LocalAddr().String()
}

func TestFirstSTUN(t *testing.T) {
	const (
		unresolvable = "stun.invalid:3478" // RFC 2606: never has a DNS record
		timeout      = 200 * time.Millisecond
	)
	up, silent := fakeSTUN(t, true), fakeSTUN(t, false)
	cases := []struct {
		name    string
		servers []string
		want    string // empty = the check must fail
	}{
		{"first answers", []string{up, silent}, up},
		{"first has no DNS record", []string{unresolvable, up}, up},
		{"first does not answer", []string{silent, up}, up},
		{"UDP blocked", []string{silent, silent}, ""},
		{"no DNS at all", []string{unresolvable}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := firstSTUN(c.servers, timeout)
			if got != c.want || (err == nil) != (c.want != "") {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}
