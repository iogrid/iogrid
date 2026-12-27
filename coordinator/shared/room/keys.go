package room

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Keys are public keys that sign passes. The zero value takes no pass.
type Keys struct{ byID map[string]ed25519.PublicKey }

// NewKeys returns a set of these keys.
func NewKeys(public ...ed25519.PublicKey) Keys {
	k := Keys{byID: map[string]ed25519.PublicKey{}}
	for _, key := range public {
		k.byID[KeyID(key)] = key
	}
	return k
}

// KeyID is the thumbprint of a key (RFC 7638), so a new key has a new id by itself.
func KeyID(public ed25519.PublicKey) string {
	sum := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + b64.EncodeToString(public) + `"}`))
	return b64.EncodeToString(sum[:])
}

// jwk is a public key as RFC 7517 and RFC 8037 write it.
type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	X   string `json:"x"`
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

// MarshalJSON writes the set as we publish it.
func (k Keys) MarshalJSON() ([]byte, error) {
	set := jwks{Keys: []jwk{}}
	for _, id := range slices.Sorted(maps.Keys(k.byID)) {
		set.Keys = append(set.Keys, jwk{Kty: "OKP", Crv: "Ed25519", Alg: "EdDSA", Use: "sig", Kid: id, X: b64.EncodeToString(k.byID[id])})
	}
	return json.Marshal(set)
}

// UnmarshalJSON reads a published set. It leaves out keys of another kind, and one whose id is not its
// own. A set without any key is an error.
func (k *Keys) UnmarshalJSON(raw []byte) error {
	var set jwks
	if err := json.Unmarshal(raw, &set); err != nil {
		return err
	}
	var public []ed25519.PublicKey
	for _, one := range set.Keys {
		x, err := b64.DecodeString(one.X)
		if err == nil && len(x) == ed25519.PublicKeySize && one.Kty == "OKP" && one.Crv == "Ed25519" && one.Use == "sig" && one.Kid == KeyID(x) {
			public = append(public, x)
		}
	}
	if len(public) == 0 {
		return errors.New("room: no key that signs passes is in the set")
	}
	*k = NewKeys(public...)
	return nil
}

const (
	// keysFresh is how long keys are used without asking again, keysLast how long after the last answer
	// while there is none, and keysAgain the shortest time between two questions.
	keysFresh = 5 * time.Minute
	keysLast  = time.Hour
	keysAgain = 10 * time.Second
	// keysWait is short: a door asks while somebody waits for it.
	keysWait = 2 * time.Second
)

// ErrNoKeys: we could not be asked for the public keys for an hour. It says nothing about the pass.
var ErrNoKeys = errors.New("room: the keys that sign passes cannot be read")

// KeySource holds the keys that we publish, for a door that lives long. It asks for keys and never about a
// pass.
type KeySource struct {
	url    string
	client *http.Client
	now    func() time.Time

	asking sync.Mutex // held by the one who asks
	mu     sync.Mutex
	keys   Keys
	read   time.Time // when we last answered
	asked  time.Time
}

// NewKeySource reads the keys at this address. client nil means http.DefaultClient.
func NewKeySource(url string, client *http.Client) *KeySource {
	if client == nil {
		client = http.DefaultClient
	}
	return &KeySource{url: url, client: client, now: time.Now}
}

// Check is Keys.Check with the present keys and the present time. An error that is no Refusal says that
// there are no keys.
func (s *KeySource) Check(ctx context.Context, text string, needs Needs) (Pass, error) {
	keyID, _, ok := split(text)
	if !ok {
		return Pass{}, Form // nobody makes us ask with a text that is no pass
	}
	keys, read := s.held()
	if _, known := keys.byID[keyID]; !known || s.now().Sub(read) >= keysFresh {
		s.ask(ctx, known && s.now().Sub(read) < keysLast)
		keys, read = s.held()
	}
	if s.now().Sub(read) >= keysLast {
		return Pass{}, ErrNoKeys
	}
	return keys.Check(text, needs, s.now())
}

func (s *KeySource) held() (Keys, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys, s.read
}

// ask reads the keys again. Who can go on without the answer does not wait for somebody else's question.
func (s *KeySource) ask(ctx context.Context, canGoOn bool) {
	if canGoOn {
		if !s.asking.TryLock() {
			return
		}
	} else {
		s.asking.Lock()
	}
	defer s.asking.Unlock()
	s.mu.Lock()
	soon := !s.asked.IsZero() && s.now().Sub(s.asked) < keysAgain
	s.mu.Unlock()
	if soon {
		return
	}
	keys, err := s.fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = s.now()
	if err == nil {
		s.keys, s.read = keys, s.asked
	}
}

func (s *KeySource) fetch(ctx context.Context) (Keys, error) {
	// The answer is for all who wait, so one of them who hangs up does not end it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keysWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return Keys{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return Keys{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Keys{}, fmt.Errorf("room: the keys: %s", resp.Status)
	}
	var keys Keys
	return keys, json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&keys)
}
