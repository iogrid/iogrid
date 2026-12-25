package mail

import (
	"context"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// mailServer takes every mail and gives on who it was for and its text.
func mailServer(t *testing.T) (port int, mails <-chan string) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	got := make(chan string, 10)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			c := textproto.NewConn(conn)
			to := ""
			for answer := "220 ready"; c.PrintfLine("%s", answer) == nil; {
				line, err := c.ReadLine()
				if err != nil {
					break
				}
				answer = "250 OK"
				if rest, ok := strings.CutPrefix(line, "RCPT TO:"); ok {
					to = rest
				}
				if line == "DATA" {
					_ = c.PrintfLine("354 go")
					text, err := c.ReadDotBytes()
					if err != nil {
						break
					}
					got <- to + "\n" + string(text)
				}
			}
			_ = c.Close()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, got
}

// A header takes one line. Whatever has more than that is refused, and no mail
// leaves.
func TestSend_EveryHeaderIsOneLine(t *testing.T) {
	port, mails := mailServer(t)
	send := func(from, fromName, to, subject string) error {
		sender, err := NewSMTP(Config{Host: "127.0.0.1", Port: port, From: from, FromName: fromName, Timeout: 5 * time.Second})
		if err != nil {
			return err
		}
		return sender.Send(context.Background(), Message{To: to, Subject: subject, TextBody: "text\r\n"})
	}
	const from, name, to, subject = "no-reply@example.org", "Example", "kate@example.org", "Your link"

	if err := send(from, name, to, subject); err != nil {
		t.Fatal(err)
	}
	select {
	case mail := <-mails:
		want := "<kate@example.org>\nFrom: \"Example\" <no-reply@example.org>\nTo: kate@example.org\nSubject: Your link\nMIME-Version: 1.0\n"
		if !strings.HasPrefix(mail, want) {
			t.Errorf("the mail begins with\n%s\nwant\n%s", mail[:min(len(mail), len(want))], want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the mail did not arrive")
	}

	// A mail server that knows no SMTPUTF8 gets the domain as DNS has it.
	for _, to := range []string{"kate@bücher.example", "kate@xn--bcher-kva.example"} {
		if err := send(from, name, to, subject); err != nil {
			t.Fatal(err)
		}
		if mail := <-mails; !strings.HasPrefix(mail, "<kate@xn--bcher-kva.example>\n") || !strings.Contains(mail, "\nTo: kate@xn--bcher-kva.example\n") {
			t.Errorf("the mail to %s begins with\n%s", to, mail[:min(len(mail), 150)])
		}
	}

	for what, breaks := range map[string]string{
		"CR LF": "\r\n", "LF": "\n", "CR": "\r", "a zero byte": "\x00", "a tab": "\t",
		"DEL": "\x7f", "NEL": "\u0085", "LS": "\u2028", "PS": "\u2029",
	} {
		more := breaks + "X-Other: 1"
		for header, err := range map[string]error{
			"From, the address": send("(a"+more+") "+from, name, to, subject),
			"From, the name":    send(from, name+more, to, subject),
			"To":                send(from, name, to+" (a"+more+")", subject),
			"Subject":           send(from, name, to, subject+more),
		} {
			if err == nil {
				t.Errorf("%s with %s was sent", header, what)
			} else if strings.Contains(err.Error(), "\n") {
				t.Errorf("%s with %s: the error has more than one line: %q", header, what, err)
			}
		}
	}
	for _, more := range []string{"Kate <kate@example.org>", "kate@example.org, ann@example.org", "kate@example.org (Kate)", ""} {
		if send(from, name, more, subject) == nil {
			t.Errorf("a mail to %q was sent", more)
		}
	}
	select {
	case mail := <-mails:
		t.Errorf("a refused mail arrived:\n%s", mail)
	case <-time.After(200 * time.Millisecond):
	}
}

// A setting that is no header is refused when the sender is made, and not with
// the first mail.
func TestNewSMTP_TheSenderIsOneLine(t *testing.T) {
	const from = "no-reply@example.org"
	for what, cfg := range map[string]Config{
		"the address": {Host: "mail.example.org", Port: 25, From: from + " (a\r\nb)"},
		"the name":    {Host: "mail.example.org", Port: 25, From: from, FromName: "Example\n"},
	} {
		if _, err := NewSMTP(cfg); err == nil {
			t.Errorf("%s has two lines, and a sender was made", what)
		}
	}
}

// Who builds a mail without Send gets the same refusal.
func TestBuildMIME_EveryHeaderIsOneLine(t *testing.T) {
	good := Message{To: "y@y.y", Subject: "hi", TextBody: "hi"}
	for header, build := range map[string]func() ([]byte, error){
		"From": func() ([]byte, error) { return buildMIME(Config{From: "x@x.x\nX-Other: 1"}, good) },
		"name": func() ([]byte, error) { return buildMIME(Config{From: "x@x.x", FromName: "x\nX-Other: 1"}, good) },
		"To":   func() ([]byte, error) { return buildMIME(Config{From: "x@x.x"}, Message{To: "y@y.y\nX-Other: 1"}) },
		"Subject": func() ([]byte, error) {
			return buildMIME(Config{From: "x@x.x"}, Message{To: "y@y.y", Subject: "hi\nX-Other: 1"})
		},
	} {
		if mail, err := build(); err == nil {
			t.Errorf("%s: built\n%s", header, mail)
		}
	}
	if _, err := buildMIME(Config{From: "x@x.x", FromName: "Bücher, \"x\""}, good); err != nil {
		t.Error(err)
	}
}
