package ping

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// ErrNotFromPing means that nobody who signs for Ping signed this message just now.
var ErrNotFromPing = errors.New("ping: the signature or the time of this message is wrong")

// errNoWay means that one of the two ways to check a message says nothing about this one: it has
// no signature of that kind, or we have nothing to check it with and need nothing.
var errNoWay = errors.New("ping: this message cannot be checked in this way")

const (
	// tolerance is how far the time of a message may be away from now.
	tolerance = 5 * time.Minute
	// mostSignatures is more than Ping sends: one for each secret and each key. Everybody can
	// send us messages, and nobody gets us to compute as long as he likes.
	mostSignatures = 16
)

// message is one that arrived, with its signatures of the two kinds that we know.
type message struct {
	id, at string
	body   []byte   // exactly the bytes that arrived
	v1     []string // with the secret that Ping and we share
	v2a    [][]byte // with a key that only Ping has
}

// opened reads the headers of a message as the Standard Webhooks specification says. A kind of
// signature that we do not know is skipped, and so is one that cannot be right.
func opened(h http.Header, body []byte, now time.Time) (*message, error) {
	m := &message{id: h.Get(wire.MessageID), at: h.Get(wire.MessageTime), body: body}
	at, err := strconv.ParseInt(m.at, 10, 64)
	if err != nil || m.id == "" || now.Sub(time.Unix(at, 0)).Abs() > tolerance {
		return nil, ErrNotFromPing
	}
	signatures := strings.Fields(h.Get(wire.Signature))
	if len(signatures) > mostSignatures {
		return nil, ErrNotFromPing
	}
	for _, signature := range signatures {
		switch kind, value, _ := strings.Cut(signature, ","); kind {
		case "v1":
			m.v1 = append(m.v1, signature)
		case "v2a":
			if raw, err := base64.StdEncoding.Strict().DecodeString(value); err == nil && len(raw) == ed25519.SignatureSize {
				m.v2a = append(m.v2a, raw)
			}
		}
	}
	if len(m.v1)+len(m.v2a) == 0 {
		return nil, ErrNotFromPing
	}
	return m, nil
}

// signed checks a message with the secrets in our file. It may hold two, and Ping may send two
// signatures, while one is replaced: one match is enough. Without a file nothing is wrong, for
// the keys of Ping do the same.
func (f files) signed(m *message) error {
	if len(m.v1) == 0 {
		return errNoWay
	}
	secrets, err := f.secrets()
	switch {
	case errors.Is(err, errNoFile):
		return errNoWay
	case err != nil:
		return err
	}
	match := false
	for _, secret := range secrets {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(m.id + "." + m.at + "."))
		mac.Write(m.body)
		want := []byte("v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		for _, got := range m.v1 {
			match = match || hmac.Equal([]byte(got), want)
		}
	}
	if !match {
		return ErrNotFromPing
	}
	return nil
}

// signed reports whether one of these keys signed a message to us. What is signed is the SHA-256
// of name, id, time and body, its 32 bytes as they are, with Ed25519 as it is: not Ed25519ph, and
// not the hash as a text. Our name comes from Ping's answer and never with the message: all shops
// at Ping may have one key, and a message to another one is none to us.
func (k *keys) signed(m *message) bool {
	hash := sha256.New()
	hash.Write([]byte(k.endpoint + "." + m.id + "." + m.at + "."))
	hash.Write(m.body)
	sum := hash.Sum(nil)
	for _, key := range k.public {
		for _, signature := range m.v2a {
			if ed25519.Verify(key, sum, signature) {
				return true
			}
		}
	}
	return false
}

// about returns the id of the payment that a signed message is about, or "" for a kind of
// message that has none.
func about(body []byte) string {
	var e wire.Event
	if json.Unmarshal(body, &e) != nil || !paymentForm.MatchString(e.Payment.ID) {
		return ""
	}
	return e.Payment.ID
}
