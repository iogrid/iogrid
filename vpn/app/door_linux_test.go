package app

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnerOfAConnection(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for _, kind := range []string{"tcp4", "tcp"} {
		mine, err := net.Dial(kind, l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if who, err := ownerOf(c, tables); err != nil || who != os.Getuid() || !isMine(c) {
			t.Error(kind, who, err)
		}

		// Lines that look like ours, and are not.
		from, to := c.RemoteAddr().(*net.TCPAddr).Port, c.LocalAddr().(*net.TCPAddr).Port
		const head, tail = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n", " 00000000:00000000 00:00000000 00000000  %d        0 1 1 0 20 4 30 10 -1\n"
		line := func(a, b, state string, who int) string { return fmt.Sprintf("   1: %s %s %s"+tail, a, b, state, who) }
		a, b := fmt.Sprintf("0100007F:%04X", from), fmt.Sprintf("0100007F:%04X", to)
		others := line(b, a, "01", 11) + line(a, b, "06", 0) + line(fmt.Sprintf("0200007F:%04X", from), b, "01", 12) + line("00000000:0000", b, "0A", 13)
		for _, l := range []struct {
			lines string
			who   int
			ok    bool
		}{
			{others, 0, false},
			{others + line(a, b, "01", 1234), 1234, true},
			{line("0000000000000000FFFF0000"+a, "0000000000000000FFFF0000"+b, "01", 77), 77, true},
			{"", 0, false},
		} {
			table := filepath.Join(t.TempDir(), "tcp")
			if err := os.WriteFile(table, []byte(head+l.lines), 0o600); err != nil {
				t.Fatal(err)
			}
			if who, err := ownerOf(c, []string{table}); who != l.who || (err == nil) != l.ok {
				t.Errorf("%d %v of\n%s", who, err, l.lines)
			}
		}
		if _, err := ownerOf(c, []string{"/does/not/exist"}); err == nil {
			t.Error("without the list of the kernel it lets somebody in")
		}
		_, _ = mine.Close(), c.Close()
	}
}
