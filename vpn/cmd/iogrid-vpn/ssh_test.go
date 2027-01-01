package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/computer"
)

const afar = "203.0.113.7 50000 198.51.100.2 22"

func TestKnowsWhoComesFromAfar(t *testing.T) {
	for who, want := range map[string]bool{
		afar: true, "2001:db8::7 50000 2001:db8::2 22": true, "::ffff:203.0.113.7 1 ::1 22": true,
		"": false, "192.168.1.7 50000 192.168.1.2 22": false, "127.0.0.1 1 127.0.0.1 22": false, "::1 1 ::1 22": false,
		"fe80::7%eth0 50000 fe80::2%eth0 22": false, "::ffff:10.0.0.7 1 ::1 22": false, "something else": false,
	} {
		t.Setenv("SSH_CONNECTION", who)
		if got := (signs{t.TempDir(), nobody}).isFromAfar(t.Context()); got != want {
			t.Errorf("%q: %v", who, got)
		}
	}
}

func nobody(context.Context) string { return "" }

// A shell in tmux was opened at the computer, or from its own network, and its person is now elsewhere.
func TestSeesWhoIsConnectedNow(t *testing.T) {
	const head = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	const tail = " 00000000:00000000 02:00097E4F 00000000     0        0 32063 2 0 20 4 29 10 -1\n"
	const local = "Remote=no\nState=active\n\n"
	for name, one := range map[string]struct {
		table, lines, sessions string
		want                   bool
	}{
		"nobody":                    {"tcp", "", local, false},
		"from afar":                 {"tcp", "   0: 026433C6:0016 077100CB:C350 01", "", true},
		"from afar by IPv6":         {"tcp6", "   0: B80D0120000000000000000002000000:0016 B80D0120000000000000000007000000:C350 01", "", true},
		"from afar in both":         {"tcp6", "   0: 0000000000000000FFFF0000026433C6:0016 0000000000000000FFFF0000077100CB:C350 01", "", true},
		"from its own network":      {"tcp", "   0: 0201A8C0:0016 0701A8C0:C350 01", "", false},
		"from itself":               {"tcp", "   0: 0100007F:0016 0100007F:C350 01", "", false},
		"its own network, in both":  {"tcp6", "   0: 0000000000000000FFFF00000201A8C0:0016 0000000000000000FFFF00000701A8C0:C350 01", "", false},
		"it waits for somebody":     {"tcp", "   0: 00000000:0016 00000000:0000 0A", "", false},
		"somebody who has gone":     {"tcp", "   0: 026433C6:0016 077100CB:C350 06", "", false},
		"something else":            {"tcp", "   0: 026433C6:01BB 077100CB:C350 01", "", false},
		"this one is there itself":  {"tcp", "   0: 026433C6:C350 077100CB:0016 01", "", false},
		"at another port":           {"tcp", "", local + "Remote=yes\nRemoteHost=203.0.113.7\nState=active\n", true},
		"with a name":               {"tcp", "", "Remote=yes\nRemoteHost=host.example.com\nState=online\n\n" + local, true},
		"from who knows where":      {"tcp", "", "Remote=yes\nRemoteHost=\nState=active\n", true},
		"a session from near":       {"tcp", "", "Remote=yes\nRemoteHost=192.168.1.7\nState=active\n\n" + local, false},
		"one that has left a shell": {"tcp", "", "Remote=yes\nRemoteHost=203.0.113.7\nState=closing\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			proc := t.TempDir()
			if one.lines != "" {
				one.lines += tail
			}
			if err := errors.Join(os.Mkdir(filepath.Join(proc, "net"), 0o700), os.WriteFile(filepath.Join(proc, "net", one.table), []byte(head+one.lines), 0o600)); err != nil {
				t.Fatal(err)
			}
			for who, isAfar := range map[string]bool{"": false, "192.168.1.7 50000 192.168.1.2 22": false, afar: true} {
				t.Setenv("SSH_CONNECTION", who)
				if got := (signs{proc, func(context.Context) string { return one.sessions }}).isFromAfar(t.Context()); got != (one.want || isAfar) {
					t.Errorf("with %q: %v", who, got)
				}
			}
		})
	}
}

// Under sudo the command itself does not have it.
func TestLooksBehindSudo(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	proc := t.TempDir()
	put := func(pid int, stat, environ string) {
		folder := filepath.Join(proc, fmt.Sprint(pid))
		if err := errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(filepath.Join(folder, "stat"), []byte(stat), 0o600),
			os.WriteFile(filepath.Join(folder, "environ"), []byte(environ), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	put(os.Getppid(), fmt.Sprintf("%d (a) b) S 9000001 1 1", os.Getppid()), "HOME=/root\x00")
	if hasShellFromAfar(proc) {
		t.Fatal("nobody is there")
	}
	put(9000001, "9000001 (bash) S 1 1 1", "HOME=/h/a\x00SSH_CONNECTION="+afar+"\x00")
	if !hasShellFromAfar(proc) {
		t.Fatal("not seen")
	}
}

func TestAsksBeforeItCutsItselfOff(t *testing.T) {
	folder, err := os.MkdirTemp("", "v") // a socket's name has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	c := computer.Client{Socket: filepath.Join(folder, "s")}
	l, err := net.Listen("unix", c.Socket)
	if err != nil {
		t.Skip("no such sockets here: ", err)
	}
	defer func() { _ = l.Close() }()
	state := make(chan string, 1)
	go func() {
		for {
			one, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(one).ReadString('\n')
			_, _ = fmt.Fprintf(one, "{\"state\":%q}\n", <-state)
			_ = one.Close()
		}
	}()
	for _, one := range []struct {
		who, state, answer string
		isAsked, goes      bool
	}{
		{afar, "off", "y\n", true, true}, {afar, "failed", "Yes\n", true, true}, {afar, "off", "\n", true, false},
		{afar, "off", "no\n", true, false}, {afar, "off", "", true, false},
		{afar, "on", "", false, true}, {"", "", "", false, true},
	} {
		t.Setenv("SSH_CONNECTION", one.who)
		if one.state != "" {
			state <- one.state
		}
		var out bytes.Buffer
		err := agree(t.Context(), c, signs{t.TempDir(), nobody}, strings.NewReader(one.answer), &out)
		if (err == nil) != one.goes || (out.Len() > 0) != one.isAsked {
			t.Errorf("%+v: %v, %q", one, err, out.String())
		}
	}
	// Who may not switch it, or has no service, hears that and is not asked.
	_ = l.Close()
	t.Setenv("SSH_CONNECTION", afar)
	if err := agree(t.Context(), c, signs{t.TempDir(), nobody}, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Error(err)
	}
}
