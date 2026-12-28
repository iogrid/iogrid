package mail

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"mime/quotedprintable"
	"net"
	"net/mail"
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

func TestBuildMIME_WithoutHTMLIsPlainText(t *testing.T) {
	body, err := buildMIME(Config{From: "x@x.x"}, Message{To: "y@y.y", Subject: "hi", TextBody: "two\r\nlines"})
	if err != nil {
		t.Fatal(err)
	}
	head, text, _ := strings.Cut(string(body), "\r\n\r\n")
	if !strings.Contains(head, "Content-Type: text/plain") || strings.Contains(head, "multipart") || text != "two\r\nlines" {
		t.Errorf("not a plain text mail:\n%s", body)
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
			err = sender.talk(ctx, ours, "y@y.y", []byte("hi"), nil)
			_ = ours.Close()
			server.Wait()
			if (err == nil) != c.want {
				t.Errorf("a server that greets after %s, for a caller with %s: %v", c.greets, c.within, err)
			}
		})
	}
}

func TestBuildMIME_ALongLineArrives(t *testing.T) {
	long := strings.Repeat("ä ", 1000) + "end"
	body, err := buildMIME(Config{From: "x@x.x"}, Message{To: "y@y.y", TextBody: long})
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(body), "\r\n") {
		if len(line) > 998 || strings.ContainsFunc(line, func(r rune) bool { return r > 126 }) {
			t.Fatalf("a server may refuse this line of %d bytes: %.60q", len(line), line)
		}
	}
	m, err := mail.ReadMessage(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil || string(text) != long || m.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
		t.Errorf("%v, %d bytes arrive of %d", err, len(text), len(long))
	}
}
