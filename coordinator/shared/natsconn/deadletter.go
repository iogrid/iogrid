package natsconn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"time"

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

	headerReason   = "Iogrid-Reason"
	headerConsumer = "Iogrid-Consumer"
	headerSubject  = "Iogrid-Subject"  // of the event
	headerStream   = "Iogrid-Stream"   // of the event
	headerSequence = "Iogrid-Sequence" // of the event in its stream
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
	if meta, err := msg.Metadata(); err == nil {
		sequence, tries = meta.Sequence.Stream, meta.NumDelivered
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
	letter, err := c.putAside(ctx, consumer, msg, sequence, unusable.Reason)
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

func (c *Client) putAside(ctx context.Context, consumer Consumer, msg jetstream.Msg, sequence uint64, reason string) (*jetstream.PubAck, error) {
	letter := nats.NewMsg(deadLetterSubject + consumer.Name)
	letter.Data = msg.Data()
	letter.Header.Set(headerReason, reason)
	letter.Header.Set(headerConsumer, consumer.Name)
	letter.Header.Set(headerSubject, msg.Subject())
	letter.Header.Set(headerStream, consumer.Stream.name)
	letter.Header.Set(headerSequence, strconv.FormatUint(sequence, 10))
	// The end of the event may not have arrived. The server drops the second letter.
	letter.Header.Set(nats.MsgIdHdr, fmt.Sprintf("%s %d %s", consumer.Stream.name, sequence, consumer.Name))
	return c.store(ctx, DeadLetters, letter)
}

// DeadLetter is what a person is told of one. The event itself is not in it.
type DeadLetter struct {
	Number                    uint64
	At                        time.Time
	Consumer, Reason, Subject string
	Bytes                     int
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

// EachDeadLetter calls f for every letter that is there, the oldest first.
func (c *Client) EachDeadLetter(ctx context.Context, f func(DeadLetter)) error {
	s, err := c.js.Stream(ctx, DeadLetters.name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for number := uint64(1); ; number++ {
		m, err := s.GetMsg(ctx, number, jetstream.WithGetMsgSubject(deadLetterSubject+">"))
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		number = m.Sequence // the next one that is there
		f(letterOf(m.Sequence, m.Time, m.Header, m.Data))
	}
}

// Replay sends the event of a dead letter to its subject again, where its consumer finds
// it like a new one, and takes the letter away. An event that is still of no use comes
// back as another letter. Every consumer knows an event that it has stored before.
func (c *Client) Replay(ctx context.Context, number uint64) error {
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
	event.Header.Set("Iogrid-Replay-Of", strconv.FormatUint(number, 10))
	event.Header.Set(nats.MsgIdHdr, fmt.Sprintf("%s %d", DeadLetters.name, number)) // called twice, sent once
	to, ok := streamFor(event.Subject, Audit, Billing)
	if !ok {
		return fmt.Errorf("dead letter %d names no subject of a stream: %q", number, event.Subject)
	}
	if _, err := c.store(ctx, to, event); err != nil {
		return err
	}
	return s.DeleteMsg(ctx, number)
}

// DeadLetterCommand is the command dead-letters of billing-svc: without arguments a list,
// `show <number>` the event as it came, `replay <number>...` sends events again.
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
	if len(args) == 0 {
		return c.EachDeadLetter(ctx, func(l DeadLetter) {
			_, _ = fmt.Fprintf(out, "%d  %s  %s  %s  %d bytes: %s\n", l.Number, l.At.UTC().Format(time.RFC3339), l.Consumer, l.Subject, l.Bytes, l.Reason)
		})
	}
	what, numbers := args[0], args[1:]
	if len(numbers) == 0 || what != "show" && what != "replay" {
		return errors.New("usage: dead-letters [show|replay <number> [<number>]]")
	}
	for _, text := range numbers {
		number, err := strconv.ParseUint(text, 10, 64)
		if err == nil && what == "show" {
			err = c.show(ctx, number, out)
		} else if err == nil {
			err = c.Replay(ctx, number)
		}
		if err != nil {
			return fmt.Errorf("dead letter %s: %w", text, err)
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
