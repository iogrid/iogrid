package proxy_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/proxy-gateway/internal/abuse"
	"github.com/iogrid/iogrid/coordinator/services/proxy-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/proxy-gateway/internal/dispatch"
)

// An open connection ends with its key, whichever way it was opened, and it
// goes on while nobody says what the key is worth.
func TestAnOpenConnectionEndsWithItsKey(t *testing.T) {
	for name, open := range map[string]func(net.Conn) error{"socks5": bySocks5, "http connect": byConnect} {
		t.Run(name, func(t *testing.T) {
			echo, stop := startEchoServer(t, "")
			defer stop()
			srv, ln := buildServer(t, dispatch.NewStaticPool([]dispatch.ProviderEntry{{ID: "prov-1", Endpoint: echo, Online: true}}),
				&abuse.StaticFilter{Verdict: abuse.Verdict{Decision: abuse.DecisionAllow}})
			defer func() { _ = ln.Close() }()
			srv.KeyEvery = 20 * time.Millisecond
			keys := srv.Validator.(*auth.Static)
			go srv.Serve(context.Background(), ln) //nolint:errcheck

			c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			if err := open(c); err != nil {
				t.Fatal(err)
			}
			keys.SetError(errors.New("billing-svc is away"))
			for i := range 10 {
				if err := echoed(c, fmt.Sprintf("%04d", i)); err != nil {
					t.Fatalf("it ended although nobody said that the key ended: %v", err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			keys.SetError(nil)
			keys.Revoke("sk_live_abc")
			for {
				err := echoed(c, "more")
				if err == nil {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				if timeout := net.Error(nil); errors.As(err, &timeout) && timeout.Timeout() {
					t.Fatal("it goes on although its key ended")
				}
				return
			}
		})
	}
}

func echoed(c net.Conn, word string) error {
	if _, err := io.WriteString(c, word); err != nil {
		return err
	}
	back := make([]byte, len(word))
	if _, err := io.ReadFull(c, back); err != nil {
		return err
	}
	if string(back) != word {
		return fmt.Errorf("%q came back as %q", word, back)
	}
	return nil
}

func bySocks5(c net.Conn) error {
	for _, step := range []struct {
		say    []byte
		answer int
	}{
		{[]byte{5, 1, 2}, 2},
		{append([]byte{1, 2, 'w', 's', 11}, "sk_live_abc"...), 2},
		{append(append([]byte{5, 1, 0, 3, 12}, "example.test"...), 1, 0xbb), 10},
	} {
		if _, err := c.Write(step.say); err != nil {
			return err
		}
		answer := make([]byte, step.answer)
		if _, err := io.ReadFull(c, answer); err != nil {
			return err
		}
		if step.answer == 10 && answer[1] != 0 {
			return fmt.Errorf("refused: %v", answer)
		}
	}
	return nil
}

func byConnect(c net.Conn) error {
	key := base64.StdEncoding.EncodeToString([]byte("ws:sk_live_abc"))
	if _, err := fmt.Fprintf(c, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\nProxy-Authorization: Basic %s\r\n\r\n", key); err != nil {
		return err
	}
	answer, err := http.ReadResponse(bufio.NewReaderSize(c, 16), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	if answer.StatusCode != http.StatusOK {
		return fmt.Errorf("refused: %s", answer.Status)
	}
	return nil
}
