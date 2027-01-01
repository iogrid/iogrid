package mail

import (
	"bufio"
	"context"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestBuildMIME_ContainsExpectedHeaders(t *testing.T) {
	cfg := Config{From: "no-reply@iogrid.org", FromName: "iogrid"}
	body, err := buildMIME(cfg, Message{To: "alice@example.com", Subject: "hi", HTMLBody: "<b>hi</b>", TextBody: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for _, want := range []string{
		"From:", "To: alice@example.com", "Subject: hi",
		"MIME-Version: 1.0", "multipart/alternative",
		"text/plain", "text/html", "<b>hi</b>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("body missing %q\n--\n%s", want, s)
		}
	}
}

func TestBuildMIME_BoundaryClosesCorrectly(t *testing.T) {
	body, err := buildMIME(Config{From: "x@x.x"}, Message{To: "y@y.y", HTMLBody: "<b>hi</b>"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	// Final boundary terminator is --<boundary>--
	if !strings.Contains(s, "--\r\n") {
		t.Errorf("missing closing terminator: %s", s)
	}
}

// TestSMTPSender_Send_RoundTripWithFakeServer pretends to be an SMTP
// server (just enough commands to satisfy net/smtp), captures the message
// the sender wrote, and asserts it round-trips.
func TestSMTPSender_Send_RoundTripWithFakeServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	gotBody := make(chan string, 1)

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		c := textproto.NewConn(conn)
		_ = c.PrintfLine("220 test ready")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			upper := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
				_ = c.PrintfLine("250-test\r\n250 SIZE 1048576")
			case strings.HasPrefix(upper, "MAIL FROM"):
				_ = c.PrintfLine("250 OK")
			case strings.HasPrefix(upper, "RCPT TO"):
				_ = c.PrintfLine("250 OK")
			case strings.HasPrefix(upper, "DATA"):
				_ = c.PrintfLine("354 Send")
				var sb strings.Builder
				br := bufio.NewReader(conn)
				for {
					l, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if strings.TrimRight(l, "\r\n") == "." {
						break
					}
					sb.WriteString(l)
				}
				_ = c.PrintfLine("250 OK")
				gotBody <- sb.String()
			case strings.HasPrefix(upper, "QUIT"):
				_ = c.PrintfLine("221 Bye")
				return
			default:
				_ = c.PrintfLine("250 OK")
			}
		}
	}()

	host, port, _ := net.SplitHostPort(listener.Addr().String())
	var portInt int
	for _, c := range port {
		portInt = portInt*10 + int(c-'0')
	}
	sender, err := NewSMTP(Config{
		Host: host, Port: portInt,
		From: "no-reply@iogrid.org", FromName: "iogrid",
		StartTLS: false,
		Timeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sender.Send(ctx, Message{
		To: "alice@example.com", Subject: "hi", HTMLBody: "<b>hi</b>", TextBody: "hi",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case body := <-gotBody:
		if !strings.Contains(body, "To: alice@example.com") {
			t.Errorf("body missing To:\n%s", body)
		}
		if !strings.Contains(body, "Subject: hi") {
			t.Errorf("body missing Subject:\n%s", body)
		}
		if !strings.Contains(body, "<b>hi</b>") {
			t.Errorf("body missing html:\n%s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("server never received body")
	}
}

// The mails with a link have to arrive as they always did.
func TestBuildMIME_TheWholeBody(t *testing.T) {
	raw, err := buildMIME(Config{From: "no-reply@site.example"}, Message{To: "ann@example.org", Subject: "Sign in", TextBody: "?token=3D — once", HTMLBody: `<a href="?token=3D">`})
	if err != nil {
		t.Fatal(err)
	}
	head, body, _ := strings.Cut(string(raw), "\r\n\r\n")
	_, line, _ := strings.Cut(head, `boundary="`)
	line = "--" + strings.TrimSuffix(line, `"`)
	if want := line + "\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n?token=3D — once\r\n" +
		line + "\r\nContent-Type: text/html; charset=\"utf-8\"\r\n\r\n<a href=\"?token=3D\">\r\n" + line + "--\r\n"; body != want {
		t.Errorf("a mail with a link has changed:\n%s", raw)
	}
}

// A server that takes the connection and then says nothing must not hold the
// sender for ever.
func TestSMTPSender_Send_GivesUpOnASilentServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	sender, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, From: "x@x.x", Timeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- sender.Send(context.Background(), Message{To: "y@y.y", TextBody: "hi"}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("sent to a server that said nothing")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for a silent server")
	}
}

// 30 seconds are for the whole conversation, or less when the caller has less.
func TestSMTPSender_HowLongAServerMayTake(t *testing.T) {
	for _, c := range []struct {
		greets, within time.Duration
		want           bool
	}{{25 * time.Second, time.Minute, true}, {31 * time.Second, time.Minute, false}, {25 * time.Second, 20 * time.Second, false}} {
		synctest.Test(t, func(t *testing.T) {
			sender, err := NewSMTP(Config{Host: "mail.example.org", From: "x@x.x"})
			if err != nil {
				t.Fatal(err)
			}
			ours, theirs := net.Pipe()
			var server sync.WaitGroup
			server.Go(func() {
				time.Sleep(c.greets)
				conn := textproto.NewConn(theirs)
				defer func() { _ = conn.Close() }()
				for answer := "220 ready"; conn.PrintfLine("%s", answer) == nil; {
					line, err := conn.ReadLine()
					if err != nil {
						return
					}
					answer = "250 OK"
					if line == "DATA" {
						_ = conn.PrintfLine("354 go")
						_, _ = conn.ReadDotBytes()
					}
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), c.within)
			defer cancel()
			err = sender.talk(ctx, ours, "y@y.y", []byte("hi"))
			_ = ours.Close()
			server.Wait()
			if (err == nil) != c.want {
				t.Errorf("a server that greets after %s, for a caller with %s: %v", c.greets, c.within, err)
			}
		})
	}
}
