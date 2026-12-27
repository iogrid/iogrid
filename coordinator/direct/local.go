package direct

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Local is an address on the customer's own computer. What goes in there comes out at the port of his program.
//
// A request takes the connection to the nearest home. Until there is one, and where there is none, it goes to
// the door: the same program over HTTPS to our service, which could read it there.
type Local struct {
	End *End
	// Door is where the program is reached over HTTPS: https://…/v1/programs/{id}/http. Without a Door a request
	// waits for a home, and fails when none comes.
	Door *url.URL
	Key  string
	HTTP http.RoundTripper

	once  sync.Once
	proxy *httputil.ReverseProxy
}

// smallBody is how much of a request is kept to ask another copy, when the first one says that the program is
// not there. Nothing has reached a program then.
const smallBody = 64 << 10

func (l *Local) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isOwn(r) {
		fail(w, http.StatusForbidden, "other_site", "This address is for programs on this computer, not for web pages of others.")
		return
	}
	l.once.Do(func() { l.proxy = newProxy(l) })
	l.proxy.ServeHTTP(w, r)
}

func newProxy(roads http.RoundTripper) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite:       func(p *httputil.ProxyRequest) { p.Out.URL.Scheme, p.Out.URL.Host = "http", "localhost" },
		Transport:     roads,
		FlushInterval: -1, // a stream arrives piece by piece
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			switch {
			case r.Context().Err() != nil: // nobody listens
			case errors.Is(err, ErrNotNow): // only without a Door
				fail(w, http.StatusServiceUnavailable, "not_connected", "No computer is connected now over a line that is encrypted from end to end, and this address uses no other.")
			case errors.Is(err, ErrNoRun):
				fail(w, http.StatusServiceUnavailable, "not_ready", "No copy of the program is ready now.")
			case errors.Is(err, ErrProgram):
				fail(w, http.StatusBadGateway, "program_failed", "The program did not answer.")
			default:
				fail(w, http.StatusBadGateway, "broken_off", "The connection broke off. The request was not repeated, for the program may have done it.")
			}
		},
	}
}

func fail(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// isOwn keeps web pages of others away. A page anywhere can send a request to an address of this computer
// (Sec-Fetch-Site says so), or let its own name lead here (then Host is that name).
func isOwn(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if ip, err := netip.ParseAddr(host); host != "localhost" && (err != nil || !ip.IsLoopback()) {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		return r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Method == http.MethodGet // he follows a link
	}
	if origin := r.Header.Get("Origin"); origin != "" && r.Header.Get("Sec-Fetch-Site") == "" {
		u, err := url.Parse(origin)
		return err == nil && u.Host == r.Host
	}
	return true
}

// RoundTrip takes the request to the nearest copy, or to the door.
func (l *Local) RoundTrip(r *http.Request) (*http.Response, error) {
	repeat, err := keepSmall(r)
	if err != nil {
		return nil, err
	}
	for _, home := range l.End.connected(r.Context(), l.Door == nil) {
		answer, err := home.RoundTrip(r)
		switch {
		case errors.Is(err, ErrNotNow), errors.Is(err, ErrNoRun) && repeat():
			continue
		}
		return answer, err
	}
	if l.Door == nil {
		return nil, ErrNotNow
	}
	return throughDoor(r, l.Door, l.Key, l.HTTP)
}

// waitForHome is how long a request without a door waits for a home.
const waitForHome = 15 * time.Second

// connected are the homes that can be asked now, the nearest first. wait: there is no other way, so it waits for the first one.
func (e *End) connected(ctx context.Context, wait bool) []*Session {
	for end := time.Now().Add(waitForHome); ; {
		all := e.Nearest()
		if len(all) > 0 || !wait || e.over.Load() || !time.Now().Before(end) {
			return all
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// keepSmall makes a request with a small body one that can be sent a second time.
func keepSmall(r *http.Request) (repeat func() bool, err error) {
	if r.Body == nil || r.Body == http.NoBody {
		return func() bool { return true }, nil
	}
	if r.ContentLength < 0 || r.ContentLength > smallBody {
		return func() bool { return false }, nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	repeat = func() bool { r.Body = io.NopCloser(bytes.NewReader(body)); return true }
	repeat()
	return repeat, nil
}

type connKey struct{}

// overStream speaks HTTP/1.1 on one stream for each request. Streams cost nothing to open, and so no request
// waits behind another one, and none is ever sent twice.
var overStream = &http.Transport{
	DisableKeepAlives:      true,
	DisableCompression:     true,
	MaxResponseHeaderBytes: 64 << 10, // as over the door
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return ctx.Value(connKey{}).(net.Conn), nil
	},
}

// RoundTrip takes one request to the program there. With ErrNotNow nothing was sent.
func (s *Session) RoundTrip(r *http.Request) (*http.Response, error) {
	conn, err := s.Dial()
	if err != nil {
		return nil, err
	}
	out := r.WithContext(context.WithValue(r.Context(), connKey{}, conn))
	own := "http://" + r.Host
	out.Host = "localhost" // as over the door
	if out.Header.Get("Origin") == own {
		out.Header.Set("Origin", "http://localhost")
	}
	return overStream.RoundTrip(out)
}

// throughDoor sends it over HTTPS to our service, with the ioGrid key in a header of its own: Authorization
// belongs to the program.
func throughDoor(r *http.Request, door *url.URL, key string, over http.RoundTripper) (*http.Response, error) {
	out := r.Clone(r.Context())
	u := *door
	u.Path, u.RawPath = u.JoinPath(r.URL.EscapedPath()).Path, u.JoinPath(r.URL.EscapedPath()).RawPath
	u.RawQuery = r.URL.RawQuery
	out.URL, out.Host = &u, u.Host
	out.Header.Set("X-Iogrid-Api-Key", key)
	if over == nil {
		over = http.DefaultTransport
	}
	return over.RoundTrip(out)
}

// Forward does the same for programs that do not speak HTTP: each connection to the listener is one to the
// port of the program. There is no door for these, so nothing is accepted before a home is connected.
func (e *End) Forward(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return errors.Join(ctx.Err(), err)
		}
		go func() {
			defer func() { _ = conn.Close() }()
			to, err := e.dialWithin(ctx, waitForHome)
			if err != nil {
				return
			}
			defer func() { _ = to.Close() }()
			splice(conn, to)
		}()
	}
}

func (e *End) dialWithin(ctx context.Context, within time.Duration) (net.Conn, error) {
	for end := time.Now().Add(within); ; {
		conn, err := e.Dial()
		if err == nil || time.Now().After(end) {
			return conn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// splice copies both ways. The end of one direction is passed on, and the other goes on until its own end.
func splice(a, b net.Conn) {
	var both sync.WaitGroup
	for _, way := range [][2]net.Conn{{a, b}, {b, a}} {
		both.Go(func() {
			_, err := io.Copy(way[0], way[1])
			if to, ok := way[0].(interface{ CloseWrite() error }); ok && err == nil {
				_ = to.CloseWrite()
				return
			}
			_ = a.Close()
			_ = b.Close()
		})
	}
	both.Wait()
}
