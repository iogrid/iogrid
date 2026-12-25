// Package server bundles the boilerplate every iogrid coordinator service
// needs: chi router + otelhttp instrumentation + prometheus /metrics +
// health/readyz handlers + graceful shutdown on SIGINT/SIGTERM.
//
// Services keep their business endpoints on the same router by passing a
// Mount callback to Run().
package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/iogrid/iogrid/coordinator/shared/health"
)

// Options configure the bundled server.
type Options struct {
	// ServiceName is logged on every line and used as the otelhttp span
	// name prefix.
	ServiceName string
	// ListenAddr defaults to :8080. Override via LISTEN_ADDR env.
	ListenAddr string
	// Logger is used for startup / shutdown lines.
	Logger *slog.Logger
	// Mount, if set, is called with the chi router after /healthz,
	// /readyz, /metrics are wired up so the service can attach its own
	// routes.
	Mount func(r chi.Router)
	// Health is the registry used for /healthz and /readyz. If nil, a
	// fresh registry is created and marked Ready immediately.
	Health *health.Registry
	// LongLivedStreams, when true, disables the request Timeout middleware
	// and the WriteTimeout / ReadTimeout on the http.Server so that
	// Connect bidi / server-stream RPCs can stay open for minutes-to-hours
	// (heartbeats, dispatch, audit feeds). Bodies still have BodyWithin.
	LongLivedStreams bool
	// BodyWithin is what the body of a request has to arrive in a service with
	// LongLivedStreams. 0: 20 s.
	BodyWithin time.Duration
	// LargerBodies names the routes whose body may be larger than JSONSize, each with
	// the most that it may have in bytes, or OwnSize: see BodySize.
	LargerBodies map[string]int64
	// SecretPaths are the beginnings of paths whose rest is a secret: whoever knows it has the
	// right. A trace holds the path of a request, so such a request has none.
	SecretPaths []string
	// StayFor is for how long Run still takes calls after it was told to stop.
	// UntilStop does not wait for it: streams end at the signal. The edge learns
	// up to 2 s late that a pod goes, and what it sends to one that is gone fails
	// or, without TLS over HTTP/2, hangs. A preStop hook would hold the signal
	// back, and the streams with it. 0: Run takes no call after the signal.
	StayFor time.Duration
}

// stopKey is where the context of every call has the one that ends when the
// service is told to stop.
type stopKey struct{}

// UntilStop returns a context that also ends when the service is told to stop. A
// handler that answers for as long as its caller listens has to end with it,
// because Run waits for every open call. All other calls may finish.
func UntilStop(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop, ok := ctx.Value(stopKey{}).(context.Context)
	if !ok {
		return ctx, cancel
	}
	forget := context.AfterFunc(stop, cancel)
	return ctx, func() {
		forget()
		cancel()
	}
}

// Run starts the HTTP server and blocks until SIGINT/SIGTERM. Returns the
// first error encountered during shutdown (nil on clean exit).
func Run(ctx context.Context, opts Options) error {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	addr := opts.ListenAddr
	if addr == "" {
		addr = os.Getenv("LISTEN_ADDR")
	}
	if addr == "" {
		addr = ":8080"
	}

	hr := opts.Health
	if hr == nil {
		hr = health.New()
		hr.MarkReady()
	}

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	if opts.LongLivedStreams {
		r.Use(BodyWithin(cmp.Or(opts.BodyWithin, bodyWithin)))
	} else {
		r.Use(middleware.Timeout(60*time.Second), plainLate)
	}
	r.Use(BodySize(opts.LargerBodies))

	r.Get("/healthz", hr.Healthz)
	r.Get("/readyz", hr.Readyz)
	r.Handle("/metrics", promhttp.Handler())

	if opts.Mount != nil {
		opts.Mount(r)
	}

	handler := otelhttp.NewHandler(r, opts.ServiceName,
		otelhttp.WithMessageEvents(otelhttp.ReadEvents, otelhttp.WriteEvents),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return !slices.ContainsFunc(opts.SecretPaths, func(path string) bool { return strings.HasPrefix(r.URL.Path, path) })
		}),
	)

	// The plain-TCP listener accepts HTTP/2 cleartext prefaces forwarded by
	// Traefik (Service appProtocol=kubernetes.io/h2c) in addition to legacy
	// HTTP/1.1 unary traffic. This is the standard Connect-RPC bidi setup —
	// without it, Traefik's h2c upstream is rejected at the SETTINGS frame
	// and the gateway returns 502, so daemon→coordinator Dispatch streams
	// never reach the handler. See issue #259.
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	// Listen for SIGINT/SIGTERM and trigger graceful shutdown.
	shutdownCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	if opts.StayFor > 0 {
		next := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Who keeps his connection would go on asking this pod. Not over HTTP/2: all
			// homes share one connection of the edge, and whoever is on his way when that
			// one closes (SetKeepAlivesEnabled closes it) gets a 500.
			if r.ProtoMajor == 1 && shutdownCtx.Err() != nil {
				w.Header().Set("Connection", "close")
			}
			next.ServeHTTP(w, r)
		})
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return context.WithValue(context.Background(), stopKey{}, shutdownCtx)
		},
	}
	if !opts.LongLivedStreams {
		srv.ReadTimeout = 30 * time.Second
		srv.WriteTimeout = 60 * time.Second
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server starting", slog.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-shutdownCtx.Done():
		log.Info("shutdown signal received, draining connections")
	}
	if opts.StayFor > 0 {
		time.Sleep(opts.StayFor)
	}

	// Requests get the time to finish. A stream would never finish by itself:
	// it is cut soon, so that the daemon moves to the next pod.
	drain := 25 * time.Second
	if opts.LongLivedStreams {
		drain = 5 * time.Second
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	err := srv.Shutdown(drainCtx)
	if opts.LongLivedStreams && errors.Is(err, context.DeadlineExceeded) {
		err = srv.Close()
	}
	if err != nil {
		log.Error("graceful shutdown failed", slog.String("error", err.Error()))
		return err
	}
	log.Info("http server stopped cleanly")
	return nil
}

// trustedHops is the number of our own proxies between the internet and a
// service: TRUSTED_PROXY_HOPS, 1 unless it is set. Each of them adds the address
// it saw at the end of X-Forwarded-For.
var trustedHops = mustHops(os.Getenv("TRUSTED_PROXY_HOPS"))

func mustHops(s string) int {
	if s == "" {
		return 1
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		panic(fmt.Sprintf("TRUSTED_PROXY_HOPS=%q is not a number of proxies", s))
	}
	return n
}

// ClientIP is the address of the client behind our proxies: what the outermost
// of them added to X-Forwarded-For, else the peer (host:port). It is the only
// place that decides this. The entries before that one, X-Real-IP, Forwarded and
// the headers of a CDN hold whatever the client sent.
func ClientIP(h http.Header, peer string) string {
	return clientIP(h, peer, trustedHops)
}

func clientIP(h http.Header, peer string, hops int) string {
	xff := strings.Split(strings.Join(h.Values("X-Forwarded-For"), ","), ",")
	if hops > 0 && hops <= len(xff) {
		if ip, err := netip.ParseAddr(strings.TrimSpace(xff[len(xff)-hops])); err == nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(peer)
	if err != nil {
		return peer
	}
	return host
}

// notOutside are the inside addresses that net/netip does not call private.
var notOutside = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // between a carrier and its customers
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved; some clouds give them to pods
	netip.MustParsePrefix("fec0::/10"),     // site-local
}

// nat64 are IPv4 addresses, in the last four bytes, as an IPv6 network writes them.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// fromOutside reads an address that ClientIP gave. It is false for one that
// cannot be that of one caller on the internet.
func fromOutside(address string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(address)
	if ip = ip.Unmap(); nat64.Contains(ip) {
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	outside := err == nil && ip.IsGlobalUnicast() && !ip.IsPrivate()
	for _, p := range notOutside {
		outside = outside && !p.Contains(ip)
	}
	return ip, outside
}

// FromOutside reports whether an address that ClientIP gave can be that of one
// caller on the internet. It is not when the entry in front does not pass the
// caller's address on: ClientIP then gives the inside address of that entry.
func FromOutside(address string) bool {
	_, ok := fromOutside(address)
	return ok
}

// Caller names, for a limit, the one caller behind an address that ClientIP
// gave: the address, or the whole /64 of an IPv6 address, which one home or one
// machine has for itself. It is "" when FromOutside says no: such callers have
// one common, larger limit.
func Caller(address string) string {
	ip, ok := fromOutside(address)
	if !ok {
		return ""
	}
	if ip.Is4() {
		return ip.String()
	}
	return netip.PrefixFrom(ip, 64).Masked().String()
}

// UnknownCallers says in the log that a limiter does not know the addresses of
// its callers. The zero value is ready for use.
type UnknownCallers struct {
	last atomic.Int64 // when the last one came, in Unix seconds
}

// Seen takes every call for which Caller gives "". It logs the first one,
// and the first one after an hour without any.
func (u *UnknownCallers) Seen(log *slog.Logger, address string) {
	now := time.Now().Unix()
	if now-u.last.Swap(now) < 3600 {
		return
	}
	log.Warn("callers come without an address of their own; one common limit counts for them all",
		slog.String("address", address),
		slog.String("check", "the entry in front must pass the caller's address on in X-Forwarded-For, "+
			"and TRUSTED_PROXY_HOPS must be the number of proxies that add an entry to it"))
}
