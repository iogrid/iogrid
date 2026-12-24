package natsconn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	retryWait    = 2 * time.Second // after something did not work
	checkStreams = time.Minute     // a service of an older release may have replaced the subjects
	publishLimit = 5 * time.Second
	fetchWait    = 5 * time.Second
)

// Client is the NATS connection of a service. NATS may be away when the service
// starts and at any time later: the client connects as soon as it is there,
// creates or extends its streams, and goes on consuming.
type Client struct {
	nc        *nats.Conn
	js        jetstream.JetStream
	log       *slog.Logger
	streams   []Stream
	connected chan struct{}
	cancel    context.CancelFunc

	mu    sync.Mutex
	cause map[string]string // the last warning of each kind
}

// Open returns a client for these streams at once, connected or not. It fails
// only when the address or the login file cannot be used at all.
func Open(servers, name string, log *slog.Logger, streams ...Stream) (*Client, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Client{log: log, streams: streams, connected: make(chan struct{}, 1), cause: map[string]string{}}
	opts := []nats.Option{
		nats.Name(name),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(retryWait),
		// The login may be put right on the server while the service runs.
		nats.IgnoreAuthErrorAbort(),
		// Without a buffer Publish fails at once while NATS is away. With one, it
		// would wait and the message would still be sent after its error.
		nats.ReconnectBufSize(-1),
		// A server that is silent and still connected is found out within half a
		// minute. By default a write waits for ever, and a ping for minutes.
		nats.PingInterval(10*time.Second),
		nats.MaxPingsOutstanding(2),
		nats.FlusherTimeout(5*time.Second),
		nats.ConnectHandler(c.onConnect),
		nats.ReconnectHandler(c.onConnect),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil { // nil: Close
				c.warn("NATS connection lost, it is opened again", err)
			}
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { c.warn("NATS reports an error", err) }),
	}
	// The first try is the only one that says why it did not work.
	nc, err := Connect(servers, opts...)
	if err != nil {
		cause := err
		if nc, err = Connect(servers, append(opts, nats.RetryOnFailedConnect(true))...); err != nil {
			return nil, err
		}
		c.warn("NATS cannot be reached yet, connecting goes on", cause)
	}
	c.nc = nc
	if c.js, err = jetstream.New(nc); err != nil {
		nc.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	go c.keepStreams(ctx)
	return c, nil
}

// Close ends the connection.
func (c *Client) Close() {
	c.cancel()
	c.nc.Close()
}

// Publish returns nil once JetStream has stored the message. While NATS is away
// it returns an error at once, so whoever holds the only record tries again.
func (c *Client) Publish(ctx context.Context, subject string, data []byte) error {
	i := slices.IndexFunc(c.streams, func(s Stream) bool {
		return slices.ContainsFunc(s.subjects, func(have string) bool { return covers(have, subject) })
	})
	if i < 0 {
		return fmt.Errorf("no stream of this service takes %s", subject)
	}
	ctx, cancel := context.WithTimeout(ctx, publishLimit)
	defer cancel()
	_, err := c.js.Publish(ctx, subject, data)
	if errors.Is(err, jetstream.ErrNoStreamResponse) {
		if err = c.ensure(ctx, c.streams[i]); err == nil {
			_, err = c.js.Publish(ctx, subject, data)
		}
	}
	return err
}

// Consume hands every message of a durable consumer to handle, which
// acknowledges it, until ctx ends.
func (c *Client) Consume(ctx context.Context, s Stream, cfg jetstream.ConsumerConfig, handle func(context.Context, jetstream.Msg)) {
	for {
		err := c.consume(ctx, s, cfg, handle)
		if ctx.Err() != nil {
			return
		}
		if c.nc.IsConnected() {
			c.warn("NATS consumer "+cfg.Durable+" stopped, it is started again", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryWait):
		}
	}
}

func (c *Client) consume(ctx context.Context, s Stream, cfg jetstream.ConsumerConfig, handle func(context.Context, jetstream.Msg)) error {
	if err := c.ensure(ctx, s); err != nil {
		return err
	}
	if have, err := c.js.Consumer(ctx, s.name, cfg.Durable); err == nil {
		cfg.DeliverPolicy = have.CachedInfo().Config.DeliverPolicy // cannot be changed
	}
	consumer, err := c.js.CreateOrUpdateConsumer(ctx, s.name, cfg)
	if err != nil {
		return err
	}
	c.log.Info("consuming from NATS", slog.String("stream", s.name), slog.String("consumer", cfg.Durable))
	for {
		batch, err := consumer.Fetch(50, jetstream.FetchMaxWait(fetchWait))
		if err != nil {
			return err
		}
		for messages := batch.Messages(); messages != nil; {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case msg, ok := <-messages:
				if !ok {
					messages = nil
					continue
				}
				handle(ctx, msg)
			}
		}
		if err := batch.Error(); err != nil {
			return err
		}
	}
}

// keepStreams creates or extends the streams whenever NATS comes up, and looks
// after them from time to time.
func (c *Client) keepStreams(ctx context.Context) {
	for {
		wait := checkStreams
		for _, s := range c.streams {
			if err := c.ensure(ctx, s); err != nil {
				wait = retryWait
				if c.nc.IsConnected() && ctx.Err() == nil {
					c.warn("NATS stream "+s.name+" is not ready", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-c.connected:
		case <-time.After(wait):
		}
	}
}

// ensure creates the stream, or adds what an existing one lacks. Everything else
// about an existing stream is the operator's.
func (c *Client) ensure(ctx context.Context, s Stream) error {
	have, err := c.js.Stream(ctx, s.name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		_, err = c.js.CreateStream(ctx, jetstream.StreamConfig{Name: s.name, Subjects: s.subjects, MaxAge: s.maxAge})
		if !errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			return err
		}
		have, err = c.js.Stream(ctx, s.name) // another service was faster
	}
	if err != nil {
		return err
	}
	cfg := have.CachedInfo().Config
	subjects := extend(cfg.Subjects, s.subjects)
	if slices.Equal(subjects, cfg.Subjects) && (s.keepFor == 0 || s.keepFor == cfg.MaxAge) {
		return nil
	}
	cfg.Subjects = subjects
	if s.keepFor != 0 {
		cfg.MaxAge = s.keepFor
	}
	_, err = c.js.UpdateStream(ctx, cfg)
	return err
}

func (c *Client) onConnect(nc *nats.Conn) {
	c.mu.Lock()
	clear(c.cause)
	c.mu.Unlock()
	c.log.Info("connected to NATS", slog.String("server", nc.ConnectedUrlRedacted()))
	select {
	case c.connected <- struct{}{}:
	default:
	}
}

// warn logs why NATS does not work, once per cause.
func (c *Client) warn(what string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cause[what] != err.Error() {
		c.cause[what] = err.Error()
		c.log.Warn(what, slog.String("error", err.Error()))
	}
}
