// Package providerauth verifies the credential a provider daemon sends.
//
// Pairing gives a daemon a provider id, and providers-svc stores the daemon's
// ECDSA public key next to it; the private key never leaves the host. The
// daemon proves who it is with a token that only this key can produce:
//
//	Authorization: Bearer iogridp1.<provider id>.<hex of the ASN.1 signature>
//
// where the signature is ECDSA over SHA-256 of
// "iogrid-provider-token:v1:<provider id>". The daemon side is
// daemon/crates/transport/src/identity.rs (provider_token).
//
// The token does not expire, like a customer's API key. It stops working when
// the provider is suspended or deactivated, when its owner removes it, and when
// the host is paired again with a new key: at once where the new key is used, and
// elsewhere within keyTTL.
package providerauth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

const prefix = "iogridp1."

// ErrInvalid means the credential is missing, malformed or wrong, or names a
// provider that may not connect. Callers learn nothing more than that.
var ErrInvalid = errors.New("providerauth: invalid provider credential")

// RemovedError is the ErrInvalid of a provider that its owner has removed from his
// account. Key says whose call it was, for a service that has to tell it so.
type RemovedError struct{ Key []byte }

func (*RemovedError) Error() string { return "providerauth: its owner has removed the provider" }

// Is makes everybody refuse it who does not ask for more.
func (*RemovedError) Is(target error) bool { return target == ErrInvalid }

// KindError is the ErrInvalid of a provider whose limit leaves out the work of the service that it calls. Key says
// whose call it was: Verify returns this error only to whoever has that key, so nobody else learns of the limit.
type KindError struct{ Key []byte }

func (*KindError) Error() string {
	return "providerauth: the limit of the provider leaves this kind of work out"
}

// Is is as for a RemovedError.
func (*KindError) Is(target error) bool { return target == ErrInvalid }

// RefuseKind answers a KindError: 403, with words that send nobody to pair his computer again, because that changes
// nothing. It returns false for every other error, and then it has answered nothing.
func RefuseKind(w http.ResponseWriter, err error) bool {
	var limited *KindError
	if !errors.As(err, &limited) {
		return false
	}
	svcauth.Error(w, http.StatusForbidden, "kind_not_allowed",
		"this computer was added for other work only; no switch on it and no other pairing changes that")
	return true
}

var idRe = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// KeyFunc returns the public key (SubjectPublicKeyInfo, DER) stored for a
// provider. It returns ErrInvalid when the provider is unknown or may not
// connect, and any other error when the key could not be looked up.
type KeyFunc func(ctx context.Context, providerID string) ([]byte, error)

func digest(providerID string) []byte {
	d := sha256.Sum256([]byte("iogrid-provider-token:v1:" + providerID))
	return d[:]
}

// Token produces the credential for a provider. Daemons do this in Rust; it is
// here for tests.
func Token(providerID string, key *ecdsa.PrivateKey) (string, error) {
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest(providerID))
	if err != nil {
		return "", err
	}
	return prefix + providerID + "." + hex.EncodeToString(sig), nil
}

// parts reads the id and the signature of a token.
func parts(token string) (id string, sig []byte, ok bool) {
	rest, ok := strings.CutPrefix(token, prefix)
	if !ok {
		return "", nil, false
	}
	id, sigHex, ok := strings.Cut(rest, ".")
	if !ok || !idRe.MatchString(id) {
		return "", nil, false
	}
	sig, err := hex.DecodeString(sigHex)
	return id, sig, err == nil
}

// SignedBy returns the provider that a token names if one of the keys of that provider has made it, and else "". It
// lets nobody in: providers-svc asks it for keys that count no more.
func SignedBy(token string, keysOf func(providerID string) [][]byte) string {
	id, sig, ok := parts(token)
	if !ok || !slices.ContainsFunc(keysOf(id), func(key []byte) bool { return signed(key, id, sig) }) {
		return ""
	}
	return id
}

// Verify checks a token and returns the id of the provider it belongs to.
func Verify(ctx context.Context, token string, keys KeyFunc) (string, error) {
	id, sig, ok := parts(token)
	if !ok {
		return "", ErrInvalid
	}
	der, limited, err := keyOf(ctx, id, keys)
	if err != nil {
		return "", err
	}
	if !signed(der, id, sig) {
		// A machine that was set up again has a new key, and a cache may have the old one still.
		old := der
		if der, limited, err = keyOf(Newest(ctx), id, keys); err != nil {
			return "", err
		}
		if bytes.Equal(der, old) || !signed(der, id, sig) {
			return "", ErrInvalid
		}
	}
	if limited != nil {
		return "", limited
	}
	return id, nil
}

// keyOf also gives the key of a provider whose limit leaves the service out: only whoever has that key hears of it.
func keyOf(ctx context.Context, id string, keys KeyFunc) (der []byte, limited *KindError, err error) {
	der, err = keys(ctx, id)
	if errors.As(err, &limited) {
		return limited.Key, limited, nil
	}
	return der, nil, err
}

// newestKey asks a KeyFunc that has a cache for the key of this moment.
type newestKey struct{}

// Newest makes Verify count only the key of this moment. It is for a call that stays open, as a stream does: whoever
// holds it asks about once a minute whether the credential that has opened it still counts, and ends it at an
// ErrInvalid. Any other error is no answer.
func Newest(ctx context.Context) context.Context { return context.WithValue(ctx, newestKey{}, true) }

// WantsNewest is for a KeyFunc that has a cache: it must ask past it.
func WantsNewest(ctx context.Context) bool { return ctx.Value(newestKey{}) != nil }

func signed(der []byte, id string, sig []byte) bool {
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	ec, ok := pub.(*ecdsa.PublicKey)
	return ok && ecdsa.VerifyASN1(ec, digest(id), sig)
}

// Authenticate returns the provider that sent the request. If the credential
// is not valid it answers the request itself (401, 403 when the provider may not
// do this kind of work, or 503 when the key could not be looked up, so that the
// daemon tries again) and returns false.
func Authenticate(w http.ResponseWriter, r *http.Request, keys KeyFunc) (string, bool) {
	id, err := Verify(r.Context(), svcauth.Bearer(r.Header), keys)
	switch {
	case err == nil:
		return id, true
	case RefuseKind(w, err):
	case errors.Is(err, ErrInvalid):
		svcauth.Error(w, http.StatusUnauthorized, "unauthenticated",
			"a valid provider credential is required; upgrade iogridd and pair this host")
	default:
		svcauth.Error(w, http.StatusServiceUnavailable, fault.Unavailable, fault.New(r, err, fault.TryAgain).Message)
	}
	return "", false
}

type ctxKey struct{}

// WithProvider records the authenticated provider on the context.
func WithProvider(ctx context.Context, providerID string) context.Context {
	return context.WithValue(ctx, ctxKey{}, providerID)
}

// Provider returns the provider recorded by WithProvider.
func Provider(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(ctxKey{}).(string)
	return id, ok
}

const (
	// keyTTL is how long RemoteKeys reuses a key without asking again, and so
	// how long a suspended provider can go on.
	keyTTL = time.Minute
	// keyMaxAge is how long a key counts after providers-svc last confirmed it,
	// while providers-svc cannot be reached. A build that ends during a restart
	// of providers-svc can still be reported.
	keyMaxAge = 15 * time.Minute
	// keyRetry is how long RemoteKeys waits before it asks a providers-svc
	// again that did not answer.
	keyRetry = 10 * time.Second
	// keyPause is how long RemoteKeys reuses a key for a signature that does not fit it. Anybody can send such
	// signatures, and they must not become as many questions to providers-svc.
	keyPause = 5 * time.Second
	// lookupTimeout must stay below the shortest limit of a caller, the 5 s of
	// the daemon's VPN health report: a caller that gives up first is not
	// served the last known key.
	lookupTimeout = 2 * time.Second
)

// errOutage marks a lookup that providers-svc did not decide: it could not be
// reached or answered with a 5xx.
var errOutage = errors.New("providerauth: providers-svc is not available")

// RemoteKeys looks keys up at providers-svc, for the services that do not own
// the providers table. kind is as for NewRemote.
func RemoteKeys(providersURL, serviceToken, kind string) KeyFunc {
	return NewRemote(providersURL, serviceToken, kind).Key
}

// EveryKind is for a service that gives a provider more than one kind of work. Its Key lets in every
// provider, whatever its limit: whoever uses it asks Limit before he gives one anything.
const EveryKind = ""

// Remote knows from providers-svc the key of each provider, and two things that have nothing to do
// with each other: what it may do at all (Limit), and whether it gets nothing new for now (Held).
type Remote struct {
	url    string
	kind   string
	client *http.Client
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]entry
}

type entry struct {
	PublicKey
	confirmed time.Time // when providers-svc last returned it
	askAgain  time.Time
	unheard   bool // the last question for it found no providers-svc
	// When it was last asked for it, nil or closed once that is over, and whether nothing was decided then.
	asked time.Time
	over  chan struct{}
	away  bool
}

// NewRemote asks the providers-svc at this address, for a service that is there for one kind of work:
// a provider whose limit does not allow this kind does not get in there, and hears why.
func NewRemote(providersURL, serviceToken, kind string) *Remote {
	return &Remote{
		url: providersURL, kind: kind, now: time.Now, cache: map[string]entry{},
		client: &http.Client{Timeout: lookupTimeout, Transport: svcauth.Transport(serviceToken, nil)},
	}
}

// Key is the KeyFunc.
func (r *Remote) Key(ctx context.Context, id string) ([]byte, error) {
	p, err := r.find(ctx, id)
	if err == nil && r.leavesOut(p) {
		return nil, &KindError{Key: p.PublicKey}
	}
	return p.PublicKey, err
}

// Limit is what the provider may do. Its errors are those of a KeyFunc.
func (r *Remote) Limit(ctx context.Context, id string) (Limit, error) {
	p, err := r.find(ctx, id)
	return p.OnlyKinds, err
}

func (r *Remote) leavesOut(p PublicKey) bool {
	return r.kind != EveryKind && !p.OnlyKinds.Allows(r.kind)
}

// find is an answer that is a minute old at most, or in an outage the last one. For whoever wants the newest it is one
// of now, and in an outage none.
func (r *Remote) find(ctx context.Context, id string) (PublicKey, error) {
	newest := WantsNewest(ctx)
	r.mu.Lock()
	e, known := r.cache[id]
	t := r.now()
	cached := known && t.Before(e.askAgain)
	if cached && newest && !t.Before(e.asked.Add(keyPause)) {
		// Of many at once only this one asks, and it goes on when its caller hangs up: the others wait for it.
		cached, ctx = false, context.WithoutCancel(ctx)
		e.asked, e.over = t, make(chan struct{})
		defer close(e.over)
		r.cache[id] = e
	}
	r.mu.Unlock()
	if cached && newest && e.over != nil {
		select {
		case <-e.over:
		case <-ctx.Done():
			return PublicKey{}, ctx.Err()
		}
		r.mu.Lock()
		e, known = r.cache[id]
		r.mu.Unlock()
		if !known {
			return PublicKey{}, ErrInvalid
		}
	}
	switch {
	case cached && newest && e.away:
		return PublicKey{}, errOutage // not "invalid": the caller may have the new key
	case cached:
		return e.PublicKey, nil
	}
	return r.ask(ctx, id)
}

// ask is the answer of now, or in an outage the last one, but for whoever wants the newest.
func (r *Remote) ask(ctx context.Context, id string) (PublicKey, error) {
	found, err := lookUp(ctx, r.client, r.url, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	e, known := r.cache[id] // another request may have got a 404 meanwhile
	switch t := r.now(); {
	case err == nil:
		r.cache[id] = entry{PublicKey: found, confirmed: t, asked: t, askAgain: t.Add(keyTTL)}
	case errors.Is(err, ErrInvalid):
		delete(r.cache, id)
	case errors.Is(err, errOutage) && known && t.Before(e.confirmed.Add(keyMaxAge)):
		e.asked, e.askAgain, e.away, e.unheard = t, t.Add(keyRetry), true, true
		r.cache[id] = e
		if !WantsNewest(ctx) {
			return e.PublicKey, nil
		}
	case known:
		e.away = true // an answer that is none, like a 429: those that wait for it must not hear "invalid"
		r.cache[id] = e
	}
	return found, err
}

// Held reports whether the last answer for this provider said that it gets nothing new. It asks
// nobody: whoever has just checked a credential with Key has that answer.
func (r *Remote) Held(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nothingNew(r.cache[id].PublicKey)
}

// Uplink is what the internet connection of the provider counts as. Like Held it is from the last answer and asks nobody;
// false: that one did not say it.
func (r *Remote) Uplink(id string) (uplink.Uplink, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.cache[id].Uplink
	if u == nil {
		return uplink.Uplink{}, false
	}
	return u.OrUnknown(), true
}

// nothingNew: a provider that got a limit since it was let in is still known to the service.
func (r *Remote) nothingNew(p PublicKey) bool { return p.Held || r.leavesOut(p) }

// HeldNow is Held with an answer of now: whoever gives a provider something new must not go by one
// that is a minute old. A provider that may not connect any more gets nothing either. In an outage
// the last answer counts, and without one it is not held: no answer must not stop all of them.
func (r *Remote) HeldNow(ctx context.Context, id string) bool {
	r.mu.Lock()
	e := r.cache[id]
	r.mu.Unlock()
	if e.unheard && r.now().Before(e.askAgain) {
		return r.nothingNew(e.PublicKey)
	}
	found, err := r.ask(ctx, id)
	if err != nil {
		return errors.Is(err, ErrInvalid) || r.Held(id)
	}
	return r.nothingNew(found)
}

// lookUp asks providers-svc for the key of one provider.
func lookUp(ctx context.Context, client *http.Client, providersURL, id string) (body PublicKey, err error) {
	if providersURL == "" {
		return body, errors.New("providerauth: PROVIDERS_SVC_URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+id+"/public-key", nil)
	if err != nil {
		return body, err
	}
	req.Header.Set(KnowsLimits, "1")
	outage := func(err error) (PublicKey, error) {
		if ctx.Err() != nil {
			// Our caller hung up, which says nothing about providers-svc. A
			// suspended provider must not live on by doing that.
			return PublicKey{}, ctx.Err()
		}
		return PublicKey{}, fmt.Errorf("%w: %v", errOutage, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return outage(err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return body, ErrInvalid
	case resp.StatusCode >= 500:
		return outage(errors.New("it answered " + resp.Status))
	case resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusGone:
		return body, fmt.Errorf("providerauth: key lookup answered %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return outage(err)
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return PublicKey{}, err
	}
	if resp.StatusCode == http.StatusGone {
		return PublicKey{}, &RemovedError{Key: body.PublicKey}
	}
	if !body.Limits {
		return outage(errors.New("it is a version that knows no limits"))
	}
	return body, nil
}

// KnowsLimits is the header of a caller who heeds PublicKey.OnlyKinds. Nobody else gets the key of a
// provider with a limit: to him it is unknown.
const KnowsLimits = "Iogrid-Knows-Limits"

// PublicKey is what providers-svc answers on
// GET /internal/v1/providers/{id}/public-key: with 200, and with 410 for a provider
// that its owner has removed. The key of such a one lets nobody in.
type PublicKey struct {
	PublicKey []byte `json:"public_key"`
	// Held: its owner has paused it, or an administrator has stopped it by hand. It connects, and
	// gets nothing new.
	Held bool `json:"held,omitempty"`
	// Limits is always true. A providers-svc from before there were limits does not say it, and what
	// it leaves out does not mean that there is none.
	Limits bool `json:"limits"`
	// OnlyKinds is what the provider may do. Without it there is no limit.
	OnlyKinds Limit `json:"only_kinds,omitzero"`
	// Uplink is what its internet connection counts as, as providers-svc measures it. Without it the answer does not say.
	Uplink *uplink.Uplink `json:"uplink,omitempty"`
}
