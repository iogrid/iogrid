package mail

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// server takes one mail and answers the dot with what it is given, or not at all. It returns what it
// has got, or "" when the mail broke off before its dot.
func server(t *testing.T, rcpt, dot string) (Config, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		c := textproto.NewConn(conn)
		_ = c.PrintfLine("220 ready")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "RCPT"):
				_ = c.PrintfLine("%s", rcpt)
			case line == "DATA":
				_ = c.PrintfLine("354 go on")
				text, err := io.ReadAll(c.DotReader())
				if err != nil {
					got <- ""
					return
				}
				got <- string(text)
				if dot == "" {
					return
				}
				_ = c.PrintfLine("%s", dot)
			default:
				_ = c.PrintfLine("250 yes")
			}
		}
	}()
	return Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, From: "no-reply@site.example", Timeout: 5 * time.Second}, got
}

func TestSend_SaysWhoHasTheMail(t *testing.T) {
	kept := errors.New("kept back")
	for name, c := range map[string]struct {
		rcpt, dot string
		hand      error
		is        error // nil: none of the three
		sent      bool
		handed    bool
		arrives   bool
	}{
		"it is taken":              {"250 yes", "250 yes", nil, nil, true, true, true},
		"no answer":                {"250 yes", "", nil, ErrNoAnswer, false, true, true},
		"later":                    {"250 yes", "451 later", nil, nil, false, true, true},
		"never":                    {"250 yes", "554 never", nil, ErrRefused, false, true, true},
		"no such mailbox":          {"550 unknown", "250 yes", nil, ErrRefused, false, false, false},
		"the mailbox is busy":      {"450 busy", "250 yes", nil, nil, false, false, false},
		"the caller keeps the dot": {"250 yes", "250 yes", kept, kept, false, true, false},
	} {
		cfg, got := server(t, c.rcpt, c.dot)
		s, err := NewSMTP(cfg)
		if err != nil {
			t.Fatal(err)
		}
		handed := false
		err = s.Send(t.Context(), Message{To: "ann@example.org", Subject: "hi", TextBody: "hi", HTMLBody: "<p>hi</p>", ID: "1",
			Handover: func(context.Context) error { handed = true; return c.hand }})
		if (err == nil) != c.sent || handed != c.handed {
			t.Errorf("%s: %v, handed over %t", name, err, handed)
		}
		for _, one := range []error{ErrNoAnswer, ErrRefused, kept} {
			if errors.Is(err, one) != (one == c.is) {
				t.Errorf("%s: %v is %v: %t", name, err, one, one != c.is)
			}
		}
		if c.rcpt == "250 yes" {
			if text := <-got; (text != "") != c.arrives {
				t.Errorf("%s: the server has %q", name, text)
			}
		}
	}
}

// What is not ASCII is encoded in a mail with an ID. One without, a mail with a link, stays as it was.
func TestBuildMIME_OtherLetters(t *testing.T) {
	text, page := "Büro is silent.\nhttps://site.example/you#mails", "<p>Büro</p>"+strings.Repeat("x", 2000)
	raw, err := buildMIME(Config{From: "no-reply@site.example"}, Message{To: "ann@example.org", Subject: "Büro is silent", TextBody: text, HTMLBody: page, ID: "7"})
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		if len(line) > 900 || strings.ContainsFunc(line, func(r rune) bool { return r > 126 }) {
			t.Errorf("a server may refuse the line %q", line)
		}
	}
	m, err := mail.ReadMessage(bufio.NewReader(strings.NewReader(string(raw))))
	if err != nil {
		t.Fatal(err)
	}
	if subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || subject != "Büro is silent" || m.Header.Get("Message-Id") != "<7@site.example>" {
		t.Errorf("%q, %v, %v", subject, err, m.Header)
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(m.Body, params["boundary"])
	for _, want := range []string{text, page} {
		p, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(p); err != nil || strings.ReplaceAll(strings.TrimSpace(string(got)), "\r\n", "\n") != want {
			t.Errorf("%q, %v, want %q", got, err, want)
		}
	}

	raw, err = buildMIME(Config{From: "no-reply@site.example"}, Message{To: "ann@example.org", Subject: "Sign in", TextBody: "?token=3D — once", HTMLBody: `<a href="?token=3D">`})
	if err != nil {
		t.Fatal(err)
	}
	head, body, _ := strings.Cut(string(raw), "\r\n\r\n")
	_, line, _ := strings.Cut(head, `boundary="`)
	line = "--" + strings.TrimSuffix(line, `"`)
	if want := line + "\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n?token=3D — once\r\n" +
		line + "\r\nContent-Type: text/html; charset=\"utf-8\"\r\n\r\n<a href=\"?token=3D\">\r\n" + line + "--\r\n"; body != want || strings.Contains(head, "Message-ID") {
		t.Errorf("a mail with a link has changed:\n%s", raw)
	}
}
