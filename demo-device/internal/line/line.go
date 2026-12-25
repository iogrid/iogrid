// Package line is the way of this machine to the relay, and the way back when it breaks (docs/contracts/demo-v1,
// "A line that breaks"). The phone is here, with everything in it, and nowhere else. So a line that breaks ends
// nothing: this side connects again, for as long as it runs. Whoever ends the demo ends its order, and with that this
// machine. Only when that word cannot come any more, because the Mac has no line at all, this side ends itself: after a day.
//
// The key of the order opens the demo once, and what is in the app may read it afterwards. To come back this side makes
// a second key. Its hash goes to the relay with the hello, the key itself only when it comes back. It stands in no file,
// in no variable that another program inherits, and in no log.
package line

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	random "math/rand/v2"
	"net"
	"net/http"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// ErrOver says that the demo is over. That is no fault.
var ErrOver = errors.New("the demo is over")

// SaysKept is in the answer of a relay that says `kept`. Without it the first key is spent with our hello, as far as
// anybody can know here.
const SaysKept = "Iogrid-Demo-Kept"

// Handshake is how long the relay may think about a connection.
var Handshake = 10 * time.Second // another one in tests

// The first try comes at once, almost; the others not so often that they hinder a relay that starts.
const (
	firstPause   = 500 * time.Millisecond
	longestPause = 5 * time.Second
)

// Line is that of one demo. One goroutine connects, reads and connects again; Greeted belongs to the one that sends,
// which has ended before the next Connect.
type Line struct {
	url, key string
	first    time.Duration
	// Alone is how long this side goes on when nobody can be reached after there was a connection. The order of a Mac
	// that is not heard of ends after 15 minutes. So by then it is over for long, and the machine must not stay for ever.
	Alone time.Duration

	again string // the second key
	hash  string // its SHA-256

	number  int  // of the connection. The relay takes no older one after a newer one
	was     bool // there was one
	greeted bool // one had our hello, as far as we know
	known   bool // the second key counts
	awaits  bool // this relay says when it does
	tries   int  // since the relay has said something

	spent chan struct{} // closed when the first key is worth nothing any more
	once  sync.Once
}

// New makes the second key. first is how long the first connection is tried when nobody answers at all.
func New(url, key string, first time.Duration) *Line {
	var b [32]byte
	_, _ = rand.Read(b[:]) // it never fails
	again := base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(again))
	return &Line{url: url, key: key, first: first, Alone: 24 * time.Hour, again: again, hash: hex.EncodeToString(sum[:]), spent: make(chan struct{})}
}

// Spent is closed when the first key opens nothing any more. Before that no program of a stranger may come here.
func (l *Line) Spent() <-chan struct{} { return l.spent }

func (l *Line) useless() { l.once.Do(func() { close(l.spent) }) }

// Next is for the hello of a new connection.
func (l *Line) Next() wire.Line {
	l.number++
	return wire.Line{Again: l.hash, Number: l.number}
}

// Awaits says whether this relay is one that will say `kept`.
func (l *Line) Awaits() bool { return l.awaits }

// Greeted: the hello of this connection is on its way.
func (l *Line) Greeted() {
	l.greeted = true
	if !l.awaits {
		l.useless()
	}
}

// Heard: the relay has said something in this connection.
func (l *Line) Heard() { l.tries = 0 }

// Kept: the relay says that the second key counts.
func (l *Line) Kept() {
	l.known = true
	l.useless()
}

// Pause is before the next connection. No two phones keep step.
func (l *Line) Pause(ctx context.Context) {
	long := min(firstPause<<l.tries, longestPause)
	l.tries = min(l.tries+1, 5)
	select {
	case <-ctx.Done():
	case <-time.After(long/2 + random.N(long/2)):
	}
}

// These the relay says of this side, and they are the same at the next try: a broken message, a wrong key, another
// connection in the place of this one, a message that is too large.
var no = []websocket.StatusCode{4400, 4401, 4409, websocket.StatusMessageTooBig}

// Again says what the end of a connection means: another one, or the end of the demo, with an error when that is a fault.
// Whatever is no word of the relay about this side means another one, also a word that nobody knows here.
func Again(err error) (again bool, _ error) {
	switch code := websocket.CloseStatus(err); {
	case code == websocket.StatusNormalClosure:
		return false, nil
	case slices.Contains(no, code):
		return false, fmt.Errorf("the relay has ended the connection: code %d", code)
	}
	return true, nil
}

// Connect tries until the relay takes this side, or says no. A relay that never answered at all is given up, and see Alone.
func (l *Line) Connect(ctx context.Context, ping func(context.Context, []byte) bool) (*websocket.Conn, error) {
	// What waits in the memory of the system cannot be dropped any more. So there is little of it.
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var set error
		err := c.Control(func(fd uintptr) { set = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 128<<10) })
		return errors.Join(err, set)
	}}
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: Handshake},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the key is for this address only
	}
	defer client.CloseIdleConnections()
	begun := time.Now()
	for second := l.known; ; {
		key := l.key
		if second {
			key = l.again
		}
		conn, res, err := websocket.Dial(ctx, l.url, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{wire.Protocol}, OnPingReceived: ping,
			HTTPHeader: http.Header{"Authorization": {"Bearer " + key}}})
		if err == nil {
			conn.SetReadLimit(wire.MaxMessage)
			l.was, l.awaits = true, res.Header.Get(SaysKept) != ""
			if second {
				l.Kept()
			}
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case res == nil:
			if !l.was && time.Since(begun) > l.first {
				return nil, fmt.Errorf("no connection to the relay: %s", why(err))
			}
		case res.StatusCode == http.StatusGone:
			return nil, ErrOver
		case res.StatusCode == http.StatusConflict && !second && l.greeted:
			second = true // our hello got there, and the word that it did has not come back
			continue
		case l.was && res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusConflict:
			// Not the relay's word: an entry that has just started says 404 until it knows its ways.
		case res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests:
			return nil, fmt.Errorf("the relay does not take this device: %d", res.StatusCode)
		}
		if l.was && time.Since(begun) > l.Alone {
			return nil, fmt.Errorf("no connection to the relay for %s", l.Alone)
		}
		l.Pause(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

// why is the reason without the addresses that an error of the network names: the maker of the app reads the log.
func why(err error) string {
	var number syscall.Errno
	var name *net.DNSError
	var late net.Error
	var trust *tls.CertificateVerificationError
	switch {
	case errors.As(err, &trust):
		return "its certificate is not good"
	case errors.As(err, &name):
		return "its name is not known"
	case errors.As(err, &number):
		return number.Error()
	case errors.As(err, &late) && late.Timeout():
		return "no answer in time"
	}
	return "it does not speak as it should"
}
