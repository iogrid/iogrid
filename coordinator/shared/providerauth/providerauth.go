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
// the provider is suspended or deactivated, and when the host is paired again
// with a new key.
package providerauth

import (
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
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const prefix = "iogridp1."

// ErrInvalid means the credential is missing, malformed or wrong, or names a
// provider that may not connect. Callers learn nothing more than that.
var ErrInvalid = errors.New("providerauth: invalid provider credential")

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

// Verify checks a token and returns the id of the provider it belongs to.
func Verify(ctx context.Context, token string, keys KeyFunc) (string, error) {
	rest, ok := strings.CutPrefix(token, prefix)
	if !ok {
		return "", ErrInvalid
	}
	id, sigHex, ok := strings.Cut(rest, ".")
	if !ok || !idRe.MatchString(id) {
		return "", ErrInvalid
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return "", ErrInvalid
	}
	der, err := keys(ctx, id)
	if err != nil {
		return "", err
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return "", ErrInvalid
	}
	ec, ok := pub.(*ecdsa.PublicKey)
	if !ok || !ecdsa.VerifyASN1(ec, digest(id), sig) {
		return "", ErrInvalid
	}
	return id, nil
}

// Authenticate returns the provider that sent the request. If the credential
// is not valid it answers the request itself (401, or 503 when the key could
// not be looked up, so that the daemon tries again) and returns false.
func Authenticate(w http.ResponseWriter, r *http.Request, keys KeyFunc) (string, bool) {
	id, err := Verify(r.Context(), svcauth.Bearer(r.Header), keys)
	switch {
	case err == nil:
		return id, true
	case errors.Is(err, ErrInvalid):
		svcauth.Error(w, http.StatusUnauthorized, "unauthenticated",
			"a valid provider credential is required; upgrade iogridd and pair this host")
	default:
		svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "provider credential could not be checked")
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

// keyTTL is how long RemoteKeys reuses a key, and so the longest a suspended
// provider can go on.
const keyTTL = time.Minute

// RemoteKeys looks keys up at providers-svc, for the services that do not own
// the providers table.
func RemoteKeys(providersURL, serviceToken string) KeyFunc {
	type entry struct {
		key     []byte
		expires time.Time
	}
	var (
		mu     sync.Mutex
		cache  = map[string]entry{}
		client = &http.Client{Timeout: 5 * time.Second, Transport: svcauth.Transport(serviceToken, nil)}
	)
	return func(ctx context.Context, id string) ([]byte, error) {
		mu.Lock()
		e, ok := cache[id]
		mu.Unlock()
		if ok && time.Now().Before(e.expires) {
			return e.key, nil
		}
		if providersURL == "" {
			return nil, errors.New("providerauth: PROVIDERS_SVC_URL is not configured")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+id+"/public-key", nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			mu.Lock()
			delete(cache, id)
			mu.Unlock()
			return nil, ErrInvalid
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("providerauth: key lookup answered %s", resp.Status)
		}
		var body PublicKey
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil {
			return nil, err
		}
		mu.Lock()
		cache[id] = entry{key: body.PublicKey, expires: time.Now().Add(keyTTL)}
		mu.Unlock()
		return body.PublicKey, nil
	}
}

// PublicKey is what providers-svc answers on
// GET /internal/v1/providers/{id}/public-key.
type PublicKey struct {
	PublicKey []byte `json:"public_key"`
}
