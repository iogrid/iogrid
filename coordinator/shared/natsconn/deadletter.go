package natsconn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// A dead letter is an event that a consumer could not use. Its data are those of the
// event, byte for byte, and its headers say the rest. docs/RUNBOOKS.md, "Dead
// letters", is for the person who finds one.
const (
	deadLetterSubject = "iogrid.deadletter." // and the name of the consumer
	replaySubject     = "iogrid.audit.deadletter.replayed"

	headerReason   = "Iogrid-Reason"
	headerConsumer = "Iogrid-Consumer"
	headerSubject  = "Iogrid-Subject"   // of the event
	headerStream   = "Iogrid-Stream"    // of the event
	headerSequence = "Iogrid-Sequence"  // of the event in its stream
	headerReplayOf = "Iogrid-Replay-Of" // of an event that was played in again: the number of its letter
)

var deadLetters = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "iogrid_dead_letters_total",
	Help: "Events that a consumer could not use and has put aside since this process started.",
}, []string{"consumer"})

// Unusable is what a handler returns for an event that no later try can store.
//
// The reason is read by a person, in an alarm and in a mail. It names the fault and
// never repeats a value of the event: that can be somebody's address.
type Unusable struct{ Reason string }

func (u Unusable) Error() string { return "unusable event: " + u.Reason }

// JSONFault says why data are no event, without the value that the text of err may hold.
func JSONFault(err error) string {
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) {
		return fmt.Sprintf("the field %q has the wrong type", wrong.Field)
	}
	return "it is not JSON of the agreed form"
}

// settle ends one delivery of an event as err, the answer of the handler, wants it.
func (c *Client) settle(ctx context.Context, consumer Consumer, msg jetstream.Msg, err error) {
	if err == nil {
		_ = msg.Ack()
		return
	}
	var sequence, tries uint64
	var at time.Time
	if meta, err := msg.Metadata(); err == nil {
		sequence, tries, at = meta.Sequence.Stream, meta.NumDelivered, meta.Timestamp
	}
	log := c.log.With(slog.String("consumer", consumer.Name), slog.String("subject", msg.Subject()), slog.Uint64("sequence", sequence))

	var unusable Unusable
	switch {
	case errors.As(err, &unusable):
	case consumer.Tries > 0 && tries >= uint64(consumer.Tries):
		// The text of err may hold a value of the event; it is in the log line of the try.
		unusable.Reason = fmt.Sprintf("given up after %d tries, the log of the service has their errors", tries)
	default:
		log.Error("an event was not stored, it is tried again", slog.Uint64("tries", tries), slog.String("error", err.Error()))
		_ = msg.NakWithDelay(consumer.Pause)
		return
	}
	// First the letter, then the end of the event: between the two it is there twice
	// and never not at all.
	letter, err := c.putAside(ctx, consumer, msg, sequence, at, unusable.Reason)
	if err != nil {
		log.Error("an event cannot be used and cannot be put aside either, it is tried again",
			slog.String("reason", unusable.Reason), slog.String("error", err.Error()))
		_ = msg.NakWithDelay(consumer.Pause)
		return
	}
	if !letter.Duplicate {
		deadLetters.WithLabelValues(consumer.Name).Inc()
		log.Error("an event cannot be used, it is put aside as a dead letter",
			slog.String("reason", unusable.Reason), slog.Uint64("dead_letter", letter.Sequence))
	}
	_ = msg.Ack()
}

func (c *Client) putAside(ctx context.Context, consumer Consumer, msg jetstream.Msg, sequence uint64, at time.Time, reason string) (*jetstream.PubAck, error) {
	letter := nats.NewMsg(deadLetterSubject + consumer.Name)
	letter.Data = msg.Data()
	letter.Header.Set(headerReason, reason)
	letter.Header.Set(headerConsumer, consumer.Name)
	letter.Header.Set(headerSubject, msg.Subject())
	letter.Header.Set(headerStream, consumer.Stream.name)
	letter.Header.Set(headerSequence, strconv.FormatUint(sequence, 10))
	// The end of the event may not have arrived. Within two minutes the server drops the
	// second letter; a later one does no harm. The time is there because the numbers begin
	// at 1 again in a stream that was made anew.
	letter.Header.Set(nats.MsgIdHdr, fmt.Sprintf("%s %d %d %s", consumer.Stream.name, sequence, at.UnixNano(), consumer.Name))
	return c.store(ctx, DeadLetters, letter)
}

// DeadLetter is what a person is told of one. The event itself is not in it.
type DeadLetter struct {
	Number   uint64    `json:"number"`
	At       time.Time `json:"at"`
	Consumer string    `json:"consumer"`
	Reason   string    `json:"reason"`
	Subject  string    `json:"subject"`
	Bytes    int       `json:"bytes"`
}

// LetterOf reads a message of the stream DeadLetters.
func LetterOf(msg jetstream.Msg) DeadLetter {
	var number uint64
	var at time.Time
	if meta, err := msg.Metadata(); err == nil {
		number, at = meta.Sequence.Stream, meta.Timestamp
	}
	return letterOf(number, at, msg.Headers(), msg.Data())
}

func letterOf(number uint64, at time.Time, h nats.Header, data []byte) DeadLetter {
	return DeadLetter{
		Number: number, At: at, Bytes: len(data),
		Consumer: h.Get(headerConsumer), Reason: h.Get(headerReason), Subject: h.Get(headerSubject),
	}
}

// each calls f for every message of a stream with this subject, the oldest first.
func (c *Client) each(ctx context.Context, from Stream, subject string, f func(*jetstream.RawStreamMsg)) error {
	s, err := c.js.Stream(ctx, from.name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for number := uint64(1); ; number++ {
		m, err := s.GetMsg(ctx, number, jetstream.WithGetMsgSubject(subject))
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		number = m.Sequence // the next one that is there
		f(m)
	}
}

// Replayed is the record of a dead letter that somebody has played in again. It is in
// AUDIT and stays there for 90 days, longer than the letter and any log.
type Replayed struct {
	At     time.Time  `json:"timestamp"`
	By     string     `json:"by"` // the name of an account
	Why    string     `json:"why"`
	Letter DeadLetter `json:"dead_letter"`
}

var (
	accountName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,62}$`)
	anyAddress  = regexp.MustCompile(`@|[0-9]+(\.[0-9]+){3}|:[0-9A-Fa-f]*:`) // of mail, IPv4, IPv6
)

// signed says what is wrong with the two texts of a record.
func signed(by, why string) error {
	switch {
	case !accountName.MatchString(by):
		return fmt.Errorf("%q is not the name of an account: letters, digits, dots, hyphens and underscores", by)
	case !strings.ContainsFunc(why, unicode.IsLetter) || len(why) > 300:
		return errors.New("say why, in words and at most 300 bytes")
	case anyAddress.MatchString(why):
		return errors.New("leave addresses out of the reason, it is kept for 90 days")
	}
	return nil
}

// Replay sends the event of a dead letter to its subject again, where its consumer finds
// it like a new one, and takes the letter away. An event that is still of no use comes
// back as another letter. Every consumer knows an event that it has stored before.
//
// First comes the record of who does it and why, so no letter goes without one.
func (c *Client) Replay(ctx context.Context, number uint64, by, why string) error {
	if err := signed(by, why); err != nil {
		return err
	}
	s, err := c.js.Stream(ctx, DeadLetters.name)
	if err != nil {
		return err
	}
	m, err := s.GetMsg(ctx, number)
	if err != nil {
		return err
	}
	event := nats.NewMsg(m.Header.Get(headerSubject))
	event.Data = m.Data
	event.Header.Set(headerReplayOf, strconv.FormatUint(number, 10))
	event.Header.Set(nats.MsgIdHdr, fmt.Sprintf("%s %d %d", DeadLetters.name, number, m.Time.UnixNano())) // called twice, sent once
	to, ok := streamFor(event.Subject, Audit, Billing)
	if !ok {
		return fmt.Errorf("dead letter %d names no subject of a stream: %q", number, event.Subject)
	}
	record := nats.NewMsg(replaySubject)
	if record.Data, err = json.Marshal(Replayed{At: time.Now().UTC(), By: by, Why: why, Letter: letterOf(m.Sequence, m.Time, m.Header, m.Data)}); err != nil {
		return err
	}
	if _, err := c.store(ctx, Audit, record); err != nil {
		return fmt.Errorf("the record of who does it cannot be stored: %w", err)
	}
	if _, err := c.store(ctx, to, event); err != nil {
		return err
	}
	return s.DeleteMsg(ctx, number)
}

var errUsage = errors.New(`usage: dead-letters [show <number>... | replay <your account> "<why>" <number>... | replays]`)

// DeadLetterCommand is the command dead-letters of billing-svc: without arguments a list of
// the letters, `show` the events as they came, `replay` sends events again, `replays` lists
// who did that, when and why.
func DeadLetterCommand(ctx context.Context, servers string, args []string, out io.Writer) error {
	// The log has the reason when NATS cannot be reached.
	log := slog.New(slog.NewTextHandler(settings.Writer(os.Stderr), &slog.HandlerOptions{Level: slog.LevelWarn}))
	c, err := Open(servers, "dead-letters", log, DeadLetters)
	if err != nil {
		return err
	}
	defer c.Close()
	if !c.nc.IsConnected() {
		return errors.New("no connection to NATS")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var do func(number uint64) error
	switch {
	case len(args) == 0:
		return c.each(ctx, DeadLetters, deadLetterSubject+">", func(m *jetstream.RawStreamMsg) {
			l := letterOf(m.Sequence, m.Time, m.Header, m.Data)
			_, _ = fmt.Fprintf(out, "%d  %s  %s  %s  %d bytes: %s\n", l.Number, l.At.UTC().Format(time.RFC3339), l.Consumer, l.Subject, l.Bytes, l.Reason)
		})
	case args[0] == "replays" && len(args) == 1:
		return c.each(ctx, Audit, replaySubject, func(m *jetstream.RawStreamMsg) {
			var r Replayed
			if err := json.Unmarshal(m.Data, &r); err != nil {
				_, _ = fmt.Fprintf(out, "record %d cannot be read: %s\n", m.Sequence, JSONFault(err))
				return
			}
			_, _ = fmt.Fprintf(out, "%s  %s  letter %d of %s (%s): %s\n", r.At.Format(time.RFC3339), r.By, r.Letter.Number, r.Letter.Consumer, r.Letter.Reason, r.Why)
		})
	case args[0] == "show" && len(args) > 1:
		args, do = args[1:], func(number uint64) error { return c.show(ctx, number, out) }
	case args[0] == "replay" && len(args) > 3:
		by, why := args[1], args[2]
		args, do = args[3:], func(number uint64) error { return c.Replay(ctx, number, by, why) }
	default:
		return errUsage
	}
	numbers := make([]uint64, len(args))
	for i, text := range args {
		if numbers[i], err = strconv.ParseUint(text, 10, 64); err != nil {
			return fmt.Errorf("%q is no number of a dead letter. %w", text, errUsage)
		}
	}
	for _, number := range numbers {
		if err := do(number); err != nil {
			return fmt.Errorf("dead letter %d: %w", number, err)
		}
	}
	return nil
}

func (c *Client) show(ctx context.Context, number uint64, out io.Writer) error {
	s, err := c.js.Stream(ctx, DeadLetters.name)
	if err != nil {
		return err
	}
	m, err := s.GetMsg(ctx, number)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", m.Data)
	return err
}
