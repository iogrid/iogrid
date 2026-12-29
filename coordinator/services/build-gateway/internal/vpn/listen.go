package vpn

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// certFor is how long a certificate counts before the files are read again.
	certFor = time.Minute
	// endWithin is what open connections have when this pod is told to stop. It is less than line.MoveWithin, so
	// that the lines are still there, and the database for the last count.
	endWithin = 20 * time.Second
)

// Listen takes the connections of the devices until the context ends. The edge passes them on without opening
// them, so the certificate is here.
func (d *Door) Listen(ctx context.Context, on net.Listener, certFile, keyFile string) error {
	certs := &certificate{cert: certFile, key: keyFile}
	if _, err := certs.get(nil); err != nil {
		return err
	}
	only2 := new(http.Protocols)
	only2.SetHTTP2(true)
	srv := &http.Server{
		Handler:   d,
		TLSConfig: &tls.Config{GetCertificate: certs.get, MinVersion: tls.VersionTLS12},
		Protocols: only2,
		HTTP2: &http.HTTP2Config{
			MaxConcurrentStreams:          maxAsked,
			MaxReceiveBufferPerStream:     256 << 10,
			MaxReceiveBufferPerConnection: 4 << 20,
			// A phone that has left its network says nothing any more.
			SendPingTimeout:  30 * time.Second,
			PingTimeout:      15 * time.Second,
			WriteByteTimeout: time.Minute,
		},
		ReadHeaderTimeout: 10 * time.Second, // also for the handshake
		IdleTimeout:       10 * time.Minute,
		MaxHeaderBytes:    8 << 10,
		// What it says names the addresses of people.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	over := make(chan struct{})
	defer context.AfterFunc(ctx, func() {
		defer close(over)
		late, cancel := context.WithTimeout(context.WithoutCancel(ctx), endWithin)
		defer cancel()
		if srv.Shutdown(late) != nil {
			_ = srv.Close()
		}
	})()
	err := srv.ServeTLS(on, "", "")
	if ctx.Err() != nil && errors.Is(err, http.ErrServerClosed) {
		<-over
		return nil
	}
	return err
}

// certificate is read again from time to time: the one who makes it puts a new one into the same files.
type certificate struct {
	cert, key string

	mu   sync.Mutex
	has  *tls.Certificate
	read time.Time
}

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.has != nil && time.Since(c.read) < certFor {
		return c.has, nil
	}
	pair, err := tls.LoadX509KeyPair(c.cert, c.key)
	switch {
	case err == nil:
		c.has = &pair
	case c.has == nil:
		return nil, err
	default: // the files are just being changed: the old one counts on
		slog.Warn("vpn: the certificate cannot be read again", slog.String("error", err.Error()))
	}
	c.read = time.Now()
	return c.has, nil
}
