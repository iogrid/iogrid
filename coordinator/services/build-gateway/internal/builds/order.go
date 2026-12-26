package builds

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"
)

// Sending an order again (ADR 0003): when the answer to POST /v1/builds is lost, nobody
// knows whether there is a build. With an Idempotency-Key the customer sends the same order
// again and gets the build of the first one, however often it arrives.

// Order is what the store keeps about an order with a key.
type Order struct {
	// Key is chosen by the customer. Two workspaces can have the same one.
	Key string
	// Fingerprint tells whether another order with this key is the same one.
	Fingerprint []byte
}

// OrderedBefore is the order that had the key first, and what Store.Create returns then.
type OrderedBefore struct {
	BuildID     string
	Fingerprint []byte
}

func (*OrderedBefore) Error() string { return "build: ordered before" }

const (
	// KeyLife is for how long a key stands for its build.
	KeyLife = 24 * time.Hour
	// maxKeyLen is what the drafts for this header and the services that have it allow.
	maxKeyLen = 255
)

// ErrKeyReused: a key was sent with two different orders. Which one the customer wants,
// nobody knows.
var ErrKeyReused = errors.New("this Idempotency-Key belongs to another order of the last 24 hours; take a new one for a new order")

// validateKey checks the value of the header Idempotency-Key.
func validateKey(key string) error {
	ok := len(key) <= maxKeyLen
	for i := range len(key) {
		ok = ok && key[i] > ' ' && key[i] < 0x7f
	}
	if !ok {
		return &ErrValidation{Field: "Idempotency-Key", Message: "must be 1 to 255 visible ASCII characters"}
	}
	return nil
}

// fingerprint is over what was understood and not over the bytes that came, so spaces and
// the order of names make no other order. Nor does a field that a newer release knows and
// this order does not have. It says nothing about the secrets to somebody who can read the
// database: with them it needs our key.
func (s *Service) fingerprint(req *SubmitRequest) []byte {
	var key []byte
	if len(req.Secrets) > 0 && s.sealer != nil {
		key = s.sealer.orders
	}
	h := hmac.New(sha256.New, key)
	_ = json.NewEncoder(h).Encode(req) // texts, numbers and maps of texts: always possible
	return h.Sum(nil)
}

// sameOrder returns the build of the order that had the key before. If that one still waits
// for its credit, this order goes on with it. ErrNotFound: it was refused and is gone.
func (s *Service) sameOrder(ctx context.Context, workspaceID string, now *Order, before *OrderedBefore) (*Build, error) {
	if !hmac.Equal(now.Fingerprint, before.Fingerprint) {
		return nil, ErrKeyReused
	}
	b, err := s.store.Get(ctx, workspaceID, before.BuildID)
	if err != nil || b.Status != StatusAwaitingCredit {
		return b, err
	}
	b, err = s.store.Update(ctx, b.ID, func(curr *Build) error {
		if curr.Status == StatusAwaitingCredit {
			curr.Hold.AskedAt = s.now()
		}
		return nil
	})
	if err != nil || b.Status != StatusAwaitingCredit {
		return b, err
	}
	return s.takeCredit(context.WithoutCancel(ctx), b, true)
}
