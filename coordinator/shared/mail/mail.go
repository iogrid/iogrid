// Package mail sends mail over SMTP. The whole surface is one interface
// (Sender.Send) so tests substitute a mock and production wires the real
// STARTTLS transport.
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Message is the payload Sender accepts. Without an HTMLBody it goes out as plain text.
type Message struct {
	To       string // one bare address, see Address
	Subject  string
	HTMLBody string
	TextBody string

	// ID is for a mail that a program writes by itself: it names the mail, the same at every try,
	// so that a mailbox can tell a second copy. Without one there is no such header.
	ID string
	// Handover is called when the server has the text and waits for the dot that ends it. After the
	// dot the mail is the server's, whatever it answers. An error here keeps the dot back, and so
	// the mail.
	Handover func(context.Context) error
}

// What a caller that tries again must tell apart. Every other error of Send is one after which the
// server does not have the mail and may take it later.
var (
	// ErrRefused: the server will not take this mail for this address, now or later.
	ErrRefused = errors.New("mail: refused for good")
	// ErrNoAnswer: the server has the whole mail and has not said whether it takes it.
	ErrNoAnswer = errors.New("mail: the server has the mail and did not answer")
)

// answered says what an error at an address or at the end of a mail means, in the words of the error.
type answered struct {
	error
	means error
}

func (a answered) Unwrap() []error { return []error{a.error, a.means} }

func refusal(err error) bool {
	var said *textproto.Error
	return errors.As(err, &said) && said.Code >= 500
}

// Sender abstracts the SMTP transport so unit tests don't need a network
// connection. The production type is SMTPSender.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// Config configures the SMTP transport.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	StartTLS bool
	// Timeout is for the whole conversation, from the greeting to the server's yes, once
	// the connection is there. Defaults to 30s.
	Timeout time.Duration
}

// connectWithin is for the connection alone.
const connectWithin = 10 * time.Second

// SMTPSender talks to a real SMTP server: Stalwart on port 587 with
// STARTTLS in production. The wire format is plain SMTP, so any MTA works
// for local dev (mailhog, mailpit).
type SMTPSender struct {
	cfg Config
}

// NewSMTP constructs a sender. Validate() ensures the From address parses
// as a valid RFC 5322 mailbox; we surface bad config early.
func NewSMTP(cfg Config) (*SMTPSender, error) {
	if cfg.Host == "" {
		return nil, errors.New("mail: SMTP host required")
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.From == "" {
		return nil, errors.New("mail: SMTP from address required")
	}
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		return nil, fmt.Errorf("mail: parse from %q: %w", cfg.From, err)
	}
	if !oneLine(cfg.From) || !oneLine(cfg.FromName) {
		return nil, errNotOneLine("From")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &SMTPSender{cfg: cfg}, nil
}

// Send dials the SMTP server, optionally STARTTLS-upgrades, and submits
// the message. Stalwart's internal-route path requires no AUTH; we keep
// PLAIN AUTH wired for the case where SMTP_USERNAME is set.
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	to, err := Address(msg.To)
	if err != nil {
		return fmt.Errorf("mail: the recipient: %w", err)
	}
	// Every mail server takes the domain as DNS has it, not each one its letters.
	_, to = Forms(to)
	msg.To = to
	body, err := buildMIME(s.cfg, msg)
	if err != nil {
		return err
	}

	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprintf("%d", s.cfg.Port))
	dialer := &net.Dialer{Timeout: connectWithin}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("mail: dial %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()
	return s.talk(ctx, conn, to, body, msg.Handover)
}

func (s *SMTPSender) talk(ctx context.Context, conn net.Conn, to string, body []byte, handover func(context.Context) error) error {
	deadline := time.Now().Add(s.cfg.Timeout)
	if earlier, ok := ctx.Deadline(); ok && earlier.Before(deadline) {
		deadline = earlier
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("mail: set deadline: %w", err)
	}

	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return fmt.Errorf("mail: smtp client: %w", err)
	}
	defer func() { _ = c.Quit() }()

	if s.cfg.StartTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		}
	}

	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("mail: smtp auth: %w", err)
		}
	}

	fromAddr, _ := mail.ParseAddress(s.cfg.From)
	if err := c.Mail(fromAddr.Address); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		err = fmt.Errorf("mail: RCPT TO: %w", err)
		if refusal(err) {
			return answered{err, ErrRefused}
		}
		return err
	}

	wr, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := wr.Write(body); err != nil {
		return fmt.Errorf("mail: write body: %w", err)
	}
	if handover != nil {
		if err := handover(ctx); err != nil {
			// The QUIT that follows would write the dot first. Without a connection it cannot.
			_ = conn.Close()
			return fmt.Errorf("mail: not handed over: %w", err)
		}
	}
	if err := wr.Close(); err != nil {
		err = fmt.Errorf("mail: close DATA: %w", err)
		var said *textproto.Error
		switch {
		case !errors.As(err, &said):
			return answered{err, ErrNoAnswer}
		case refusal(err):
			return answered{err, ErrRefused}
		}
		return err
	}
	return nil
}

// errNotOneLine refuses a header. It does not quote what stands in it.
func errNotOneLine(header string) error {
	return fmt.Errorf("mail: a line end or a control character in %s", header)
}

// buildMIME returns a multipart/alternative payload with both plain-text
// and HTML parts, or the plain text alone when there is no HTML. Boundary
// is fixed-length-random per message so even a pathological MTA cannot
// collapse parts.
func buildMIME(cfg Config, msg Message) ([]byte, error) {
	boundary := fmt.Sprintf("iogrid-%d", time.Now().UnixNano())
	from := cfg.From
	if cfg.FromName != "" {
		from = fmt.Sprintf("%q <%s>", cfg.FromName, cfg.From)
	}
	if !oneLine(cfg.FromName) { // %q writes a line end as \n
		return nil, errNotOneLine("From")
	}
	var b bytes.Buffer
	headers := [][2]string{{"From", from}, {"To", msg.To}, {"Subject", msg.Subject}}
	if msg.ID != "" {
		sender, err := mail.ParseAddress(cfg.From)
		if err != nil {
			return nil, fmt.Errorf("mail: parse from: %w", err)
		}
		headers = append(headers, [2]string{"Message-ID", "<" + msg.ID + "@" + domainOf(sender.Address) + ">"}, [2]string{"Auto-Submitted", "auto-generated"})
	}
	for _, header := range headers {
		if !oneLine(header[1]) {
			return nil, errNotOneLine(header[0])
		}
		if header[0] == "Subject" {
			header[1] = mime.QEncoding.Encode("utf-8", header[1]) // changes nothing in one of plain ASCII
		}
		fmt.Fprintf(&b, "%s: %s\r\n", header[0], header[1])
	}
	fmt.Fprintf(&b, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	if msg.HTMLBody == "" {
		// A server may refuse a line of more than 998 characters, or one that is not ASCII.
		fmt.Fprintf(&b, "Content-Type: text/plain; charset=\"utf-8\"\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		w := quotedprintable.NewWriter(&b)
		_, err := w.Write([]byte(msg.TextBody))
		err = errors.Join(err, w.Close())
		return b.Bytes(), err
	}
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=\"%s\"\r\n", boundary)
	fmt.Fprintf(&b, "\r\n")

	for _, part := range [][2]string{{"text/plain", msg.TextBody}, {"text/html", msg.HTMLBody}} {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=\"utf-8\"\r\n", boundary, part[0])
		// The mails with a link, which have no ID, leave as they always did.
		if msg.ID == "" || plain(part[1]) {
			fmt.Fprintf(&b, "\r\n%s\r\n", part[1])
			continue
		}
		fmt.Fprintf(&b, "Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		w := quotedprintable.NewWriter(&b)
		if _, err := w.Write([]byte(part[1])); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
}

// plain reports whether every server takes a text as it is: ASCII, and no line near the limit of 998.
func plain(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if len(line) > 900 || strings.ContainsFunc(line, func(r rune) bool { return r > unicode.MaxASCII }) {
			return false
		}
	}
	return true
}

// --- in-memory sender (tests) --------------------------------------------

// MemorySender captures every Send call in memory. Used by unit tests.
// The Inbox slice retains messages in arrival order.
type MemorySender struct {
	Inbox []Message
	Fail  error

	sending sync.Mutex // some mails are sent in the background
}

// Send implements Sender. It takes the recipients that SMTPSender takes.
func (m *MemorySender) Send(ctx context.Context, msg Message) error {
	if _, err := Address(msg.To); err != nil {
		return err
	}
	m.sending.Lock()
	defer m.sending.Unlock()
	if m.Fail != nil {
		return m.Fail
	}
	if msg.Handover != nil {
		if err := msg.Handover(ctx); err != nil {
			return err
		}
	}
	m.Inbox = append(m.Inbox, msg)
	return nil
}

// LastTo returns the To address of the most recently sent message, or
// "" when the inbox is empty. Convenience for tests.
func (m *MemorySender) LastTo() string {
	if len(m.Inbox) == 0 {
		return ""
	}
	return m.Inbox[len(m.Inbox)-1].To
}

// LastContains reports whether the most recent message's text or HTML
// body contains the substring. Used to assert link inclusion.
func (m *MemorySender) LastContains(needle string) bool {
	if len(m.Inbox) == 0 {
		return false
	}
	last := m.Inbox[len(m.Inbox)-1]
	return strings.Contains(last.TextBody, needle) || strings.Contains(last.HTMLBody, needle)
}
