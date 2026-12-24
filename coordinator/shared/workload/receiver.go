package workload

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// AccountsVar names the service accounts that are not called like the service, as
// in "web=shop-web gateway-bff=shop-gateway-bff". They are of the namespace of
// the receiver.
const AccountsVar = "IOGRID_WORKLOAD_ACCOUNTS"

// What a receiver finds: the label "result" of the counter.
const (
	isOK        = "ok"
	isStale     = "stale"     // as ok, by keys that are too old: the API server does not answer (keepStale)
	isMissing   = "missing"   // the call has no token
	isMalformed = "malformed" // what it has is none
	isSignature = "signature" // not signed with a key of this cluster, or not in the way of that key
	isIssuer    = "issuer"    // of another cluster
	isAudience  = "audience"  // for another receiver
	isTime      = "time"      // expired, or not valid yet
	isCaller    = "caller"    // a service that has no such call, or none of ours
	isKeys      = "keys"      // the keys of the cluster cannot be read, so nobody knows
)

// unknown is the label "caller" when no token says who it was.
const unknown = "unknown"

var counted = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "iogrid",
	Name:      "workload_calls_total",
	Help: "Calls that only some services may make, by who the caller has shown to be (docs/RUNBOOKS.md, section 6). " +
		"No call is refused because of it.",
}, []string{"receiver", "caller", "result"})

// Receiver counts who calls this service. The nil Receiver counts nothing.
type Receiver struct {
	name     string
	log      *slog.Logger
	accounts map[string]string // service account -> caller
	cluster  *cluster
	waiting  chan struct{} // the checks that wait for the keys
	lines    hourly
}

// NewReceiver returns the Receiver of the service with this name, and begins to
// read the keys of the cluster. It never fails: what stands against it is counted
// with every call.
func NewReceiver(name string, log *slog.Logger) *Receiver {
	rc := &Receiver{
		name: name, log: log, accounts: map[string]string{},
		cluster: newCluster(log),
		waiting: make(chan struct{}, 128),
	}
	account := map[string]string{} // caller -> service account
	for _, c := range callers {
		account[c] = c
	}
	for _, field := range strings.Fields(os.Getenv(AccountsVar)) {
		c, a, _ := strings.Cut(field, "=")
		if account[c] == "" || a == "" {
			log.Error(AccountsVar+" has an entry that is not <caller>=<service account>", slog.String("entry", field))
			continue
		}
		account[c] = a
	}
	has := map[string][]string{} // service account -> callers
	for _, c := range callers {
		has[account[c]] = append(has[account[c]], c)
	}
	for a, all := range has {
		if len(all) > 1 {
			log.Error(AccountsVar+" gives several callers one service account, so it shows none of them",
				slog.String("account", a), slog.String("callers", strings.Join(all, " ")))
			continue
		}
		rc.accounts[a] = all[0]
	}
	// A series that begins at its first bad call hides that call from increase().
	for _, result := range []string{isMissing, isMalformed, isSignature, isIssuer, isAudience, isTime, isCaller, isKeys} {
		counted.WithLabelValues(name, unknown, result)
	}
	for _, c := range callers {
		for _, result := range []string{isStale, isAudience, isTime, isCaller} { // the others name no caller
			counted.WithLabelValues(name, c, result)
		}
	}
	return rc
}

// From returns a middleware that counts each call. from are the services that make
// it, and only they.
func (rc *Receiver) From(from ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rc.Count(r, from...)
			next.ServeHTTP(w, r)
		})
	}
}

// Count counts one call that only the services in from make, and takes the token
// out of the request, so that no handler passes it on or prints it. It returns at
// once: a check that has to wait for the keys goes on beside the call.
func (rc *Receiver) Count(r *http.Request, from ...string) {
	if rc == nil {
		return
	}
	raw := strings.Join(r.Header.Values(Header), ",") // two of them are no token
	r.Header.Del(Header)
	t, good := parse(raw)
	now, address := time.Now(), r.RemoteAddr
	switch {
	case raw == "":
		rc.record(finding{unknown, isMissing, ""}, from, address)
		return
	case !good:
		rc.record(finding{unknown, isMalformed, ""}, from, address)
		return
	}
	known, k, err := rc.cluster.key(t.keyID, false)
	if !errors.Is(err, errNotYet) {
		rc.record(rc.check(t, known, k, err, now, from), from, address)
		return
	}
	select {
	case rc.waiting <- struct{}{}:
		go func() {
			defer func() { <-rc.waiting }()
			known, k, err := rc.cluster.key(t.keyID, true)
			rc.record(rc.check(t, known, k, err, now, from), from, address)
		}()
	default:
		rc.record(finding{unknown, isKeys, "too many calls wait for the keys of the cluster"}, from, address)
	}
}

// finding is what a check comes to. detail holds no token: it is what a token
// says whose signature is good, or an error of ours.
type finding struct{ caller, result, detail string }

// check judges a token by the key that it names, or by why there is none.
func (rc *Receiver) check(t token, known published, k publicKey, err error, now time.Time, from []string) finding {
	switch {
	case errors.Is(err, errNoSuchKey):
		return finding{unknown, isSignature, err.Error()}
	case err != nil:
		return finding{unknown, isKeys, err.Error()}
	case !k.signed(t):
		return finding{unknown, isSignature, ""}
	}

	// From here on the words are those of whoever has the key.
	who := unknown
	if account, ours := strings.CutPrefix(t.claims.Subject, "system:serviceaccount:"+known.namespace+":"); ours {
		if c := rc.accounts[account]; c != "" {
			who = c
		}
	}
	switch {
	case t.claims.Issuer != known.issuer:
		return finding{unknown, isIssuer, t.claims.Issuer} // its accounts are not ours
	case !slices.Contains(t.claims.Audience, Audience(rc.name)):
		return finding{who, isAudience, strings.Join(t.claims.Audience, " ")}
	case !t.claims.validAt(now):
		return finding{who, isTime, ""}
	case !slices.Contains(from, who):
		return finding{who, isCaller, t.claims.Subject}
	case known.stale:
		return finding{who, isStale, ""}
	}
	return finding{who, isOK, ""}
}

// record adds the call to the counter, and writes one line an hour for each kind.
func (rc *Receiver) record(f finding, from []string, address string) {
	counted.WithLabelValues(rc.name, f.caller, f.result).Inc()
	expected := strings.Join(from, " ")
	n, due := rc.lines.due(f.caller+" "+f.result+" "+expected, time.Now())
	if !due {
		return
	}
	attrs := []any{slog.String("caller", f.caller), slog.String("result", f.result), slog.Int("calls", n),
		slog.String("expected", expected)}
	if f.result == isOK || f.result == isStale {
		rc.log.Info("a caller has shown which service it is", attrs...)
		return
	}
	if host, _, err := net.SplitHostPort(address); err == nil {
		attrs = append(attrs, slog.String("from", host))
	}
	if f.detail != "" {
		attrs = append(attrs, slog.String("detail", f.detail))
	}
	rc.log.Warn("a caller has not shown that it is the expected service; the call went on", attrs...)
}

// hourly lets one line an hour through for each kind.
type hourly struct {
	mu    sync.Mutex
	kinds map[string]*kind
}

type kind struct {
	last  time.Time
	calls int // since the last line
}

// due reports whether a line may be written now, and how many calls it stands for.
func (h *hourly) due(name string, now time.Time) (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := h.kinds[name]
	if k == nil {
		if h.kinds == nil {
			h.kinds = map[string]*kind{}
		}
		k = &kind{}
		h.kinds[name] = k
	}
	k.calls++
	if !k.last.IsZero() && now.Sub(k.last) < time.Hour {
		return 0, false
	}
	n := k.calls
	k.last, k.calls = now, 0
	return n, true
}
