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
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"sync"
	"time"
)

// Message is the payload Sender accepts. Without an HTMLBody it goes out as plain text.
type Message struct {
	To       string // one bare address, see Address
	Subject  string
	HTMLBody string
	TextBody string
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
	return s.talk(ctx, conn, to, body)
}

func (s *SMTPSender) talk(ctx context.Context, conn net.Conn, to string, body []byte) error {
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
		return fmt.Errorf("mail: RCPT TO: %w", err)
	}

	wr, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := wr.Write(body); err != nil {
		return fmt.Errorf("mail: write body: %w", err)
	}
	if err := wr.Close(); err != nil {
		return fmt.Errorf("mail: close DATA: %w", err)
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
	for _, header := range [][2]string{{"From", from}, {"To", msg.To}, {"Subject", msg.Subject}} {
		if !oneLine(header[1]) {
			return nil, errNotOneLine(header[0])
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

	fmt.Fprintf(&b, "--%s\r\n", boundary)
	fmt.Fprintf(&b, "Content-Type: text/plain; charset=\"utf-8\"\r\n\r\n")
	b.WriteString(msg.TextBody)
	fmt.Fprintf(&b, "\r\n")

	fmt.Fprintf(&b, "--%s\r\n", boundary)
	fmt.Fprintf(&b, "Content-Type: text/html; charset=\"utf-8\"\r\n\r\n")
	b.WriteString(msg.HTMLBody)
	fmt.Fprintf(&b, "\r\n")

	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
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
func (m *MemorySender) Send(_ context.Context, msg Message) error {
	if _, err := Address(msg.To); err != nil {
		return err
	}
	m.sending.Lock()
	defer m.sending.Unlock()
	if m.Fail != nil {
		return m.Fail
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
