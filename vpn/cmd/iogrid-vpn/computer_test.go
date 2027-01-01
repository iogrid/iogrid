package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/iogrid/iogrid/vpn/computer"
)

// service stands in for the real one, and gives these answers one after another. The last one stays.
func service(t *testing.T, answers ...computer.Status) computer.Client {
	t.Helper()
	folder, err := os.MkdirTemp("", "vpn") // t.TempDir is too long for the name of a socket on a Mac
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	l, err := net.Listen("unix", filepath.Join(folder, "s"))
	if err != nil {
		t.Skip("no sockets of this kind here: ", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var mu sync.Mutex
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			_, _ = bufio.NewReader(c).ReadString('\n')
			_ = json.NewEncoder(c).Encode(answers[0])
			if len(answers) > 1 {
				answers = answers[1:]
			}
			mu.Unlock()
			_ = c.Close()
		}
	}()
	return computer.Client{Socket: filepath.Join(folder, "s")}
}

func TestOnInAHotel(t *testing.T) {
	waits := computer.Status{State: computer.Connecting, Place: "de-frankfurt", Reason: computer.SignIn}
	isOn := computer.Status{State: computer.On, Place: "de-frankfurt", Since: "2027-01-01T10:00:00Z"}
	// The VPN has waited since before, and the try that begins now works.
	var out bytes.Buffer
	if err := on(t.Context(), service(t, waits, waits, waits, isOn), "", &out); err != nil || !strings.HasPrefix(out.String(), "On.") {
		t.Errorf("%v %q", err, out.String())
	}
	// It was not waiting, and has to now.
	begins := computer.Status{State: computer.Connecting, Place: "de-frankfurt"}
	if err := on(t.Context(), service(t, begins, waits), "", &out); !errors.Is(err, computer.SignIn) {
		t.Error(err)
	}
	waits.Reason = computer.ServiceDown
	if err := on(t.Context(), service(t, begins, waits), "", &out); !errors.Is(err, computer.ServiceDown) || !strings.Contains(err.Error(), "goes on trying") {
		t.Error(err)
	}
	if line := sentenceOf(waits); !strings.HasPrefix(line, "Not protected now.") {
		t.Error(line)
	}
}

// It is off, and the network could not be put back: "off" neither says that all is well nor waits for ever.
func TestOffDoesNotWork(t *testing.T) {
	var out bytes.Buffer
	c := service(t, computer.Status{State: computer.On}, computer.Status{State: computer.Failed, Reason: computer.Broken})
	if err := off(t.Context(), c, &out); !errors.Is(err, computer.Broken) || out.Len() != 0 {
		t.Errorf("%v %q", err, out.String())
	}
}
