package main

import (
	"bufio"
	"bytes"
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
		if got := isFromAfar(t.TempDir()); got != want {
			t.Errorf("%q: %v", who, got)
		}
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
	if isFromAfar(proc) {
		t.Fatal("nobody is there")
	}
	put(9000001, "9000001 (bash) S 1 1 1", "HOME=/h/a\x00SSH_CONNECTION="+afar+"\x00")
	if !isFromAfar(proc) {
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
		err := agree(t.Context(), c, t.TempDir(), strings.NewReader(one.answer), &out)
		if (err == nil) != one.goes || (out.Len() > 0) != one.isAsked {
			t.Errorf("%+v: %v, %q", one, err, out.String())
		}
	}
	// Who may not switch it, or has no service, hears that and is not asked.
	_ = l.Close()
	t.Setenv("SSH_CONNECTION", afar)
	if err := agree(t.Context(), c, t.TempDir(), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Error(err)
	}
}
