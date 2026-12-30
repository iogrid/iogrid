package ping

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

const (
	// keysApart is how long after one question for the keys of a shop there is no other one,
	// whoever has a reason for it: everybody can send us messages that fit no key.
	keysApart = time.Minute
	// keysLast is the age at which the next round reads them again, so that none is older than an hour.
	keysLast = 59 * time.Minute
	// keysWithin is how long one question may take: a turn, a call, and a moment for the rest.
	keysWithin = longestTurn + callTimeout + time.Second
	// roundWaits is how long a round waits for its minute to be over. The one before asked a
	// moment after it began, and the next one is a whole minute away.
	roundWaits = 10 * time.Second
	// keysMissed is how long Ping may not have told us any key before an operator hears of it.
	keysMissed = time.Hour
)

// keys are what Ping has told us about its signatures for one shop. Public, and no secret.
type keys struct {
	endpoint string // the name of the shop at Ping, which is a part of what is signed
	public   []ed25519.PublicKey
	read     time.Time
}

var (
	// errNoKeys is about a shop that nobody could ask yet.
	errNoKeys = errors.New("ping: we do not have the keys yet that its messages are signed with")
	// errAsking is about a shop that somebody asks right now. Nobody waits for that: everybody can
	// send us messages, and each that waits is held in our memory.
	errAsking = errors.New("ping: the keys that its messages are signed with are just being read")
)

// badKeys is an answer with keys that is not what we agreed on: a person has to look.
type badKeys struct{ why string }

func (b *badKeys) Error() string {
	return "ping: the answer with the keys of its messages is not what we agreed on: " + b.why
}

var publicForm = regexp.MustCompile(`^whpk_[A-Za-z0-9+/]{43}=$`)

// eventKeys asks for the keys that check the messages to this shop. All of the answer is good, or
// nothing of it.
func (c *client) eventKeys(ctx context.Context) (*keys, error) {
	raw, err := c.call(ctx, http.StatusOK, http.MethodGet, wire.EventKeys, "", "")
	if err != nil {
		return nil, err
	}
	var said wire.KeySet
	switch {
	case json.Unmarshal(raw, &said) != nil:
		return nil, &badKeys{"it is no list of keys"}
	case said.EndpointID == "" || strings.Contains(said.EndpointID, "."): // it could end anywhere in what is signed
		return nil, &badKeys{"endpointId"}
	case len(said.Keys) == 0:
		return nil, &badKeys{"it has no key"}
	}
	k := &keys{endpoint: said.EndpointID}
	for _, text := range said.Keys {
		key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(text, "whpk_"))
		if err != nil || !publicForm.MatchString(text) || len(key) != ed25519.PublicKeySize {
			return nil, &badKeys{"a key"}
		}
		if !ownable(key) {
			return nil, &badKeys{"a key that belongs to nobody, or to everybody"}
		}
		k.public = append(k.public, key)
	}
	return k, nil
}

// signer is who signs the messages to one shop.
type signer struct {
	shop  ledger.Shop
	since time.Time            // when we got to know the shop
	held  atomic.Pointer[keys] // of the last good answer: a bad one, or none, changes nothing

	asking sync.Mutex // whoever has it asks, and nobody waits for it. It guards the two below
	asked  time.Time  // when the last question ended
	failed error      // and why it brought nothing, if so
}

// keyring has the signers of all our shops. It is only in memory: each replica reads for itself.
type keyring struct {
	mu  sync.Mutex
	all []*signer
}

func (k *keyring) signers() []*signer {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.all)
}

// know takes the shops that there are; none ever goes. One that has moved to another address is
// asked anew, and what the old address said does not count any more.
func (k *keyring) know(shops []ledger.Shop, now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, shop := range shops {
		switch i := slices.IndexFunc(k.all, func(by *signer) bool { return by.shop.Number == shop.Number }); {
		case i < 0:
			k.all = append(k.all, &signer{shop: shop, since: now})
		case k.all[i].shop != shop:
			k.all[i] = &signer{shop: shop, since: now}
		}
	}
}

// of returns the signer of a shop, or nil while we do not know the shop.
func (k *keyring) of(shop ledger.Shop) *signer {
	for _, by := range k.signers() {
		if by.shop.Address == shop.Address && by.shop.Wallet == shop.Wallet {
			return by
		}
	}
	return nil
}

// learn asks Ping for the keys of a shop, and returns what came of the last question. That one may
// be somebody else's: there is one at a time and one a minute, also when it brings nothing.
// Patience is how long the caller waits for that minute to be over.
func (s *Shop) learn(ctx context.Context, by *signer, patience time.Duration) error {
	if !by.asking.TryLock() {
		return errAsking
	}
	defer by.asking.Unlock()
	if left := keysApart - s.now().Sub(by.asked); !by.asked.IsZero() && left > 0 {
		if left > patience {
			return by.failed
		}
		select {
		case <-time.After(left):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ask, stop := context.WithTimeout(ctx, keysWithin)
	defer stop()
	fresh, err := s.at(by.shop).eventKeys(ask)
	before := by.failed
	by.asked, by.failed = s.now(), err
	if err != nil {
		if ctx.Err() == nil && (before == nil || kindOf(before) != kindOf(err)) { // once, and not every minute
			s.log.Warn("the keys of Ping's messages were not read. Those from before still count, if there are any",
				slog.Int64("shop", by.shop.Number), slog.String("error", err.Error()))
		}
		s.report(ctx, err)
		return err
	}
	fresh.read = by.asked
	old := by.held.Swap(fresh)
	if old == nil || old.endpoint != fresh.endpoint || !slices.EqualFunc(old.public, fresh.public, func(a, b ed25519.PublicKey) bool { return a.Equal(b) }) {
		s.log.Info("Ping has told us the keys that it signs its messages with", slog.Int64("shop", by.shop.Number), slog.Int("keys", len(fresh.public)))
	}
	return nil
}

// keep reads the keys of a shop when there are none, or when they are an hour old. What goes
// wrong is in the log then, and the next round tries again.
func (s *Shop) keep(ctx context.Context, by *signer) {
	if held := by.held.Load(); held == nil || s.now().Sub(held.read) >= keysLast {
		_ = s.learn(ctx, by, roundWaits)
	}
}

// hear reads the keys of the shop that the settings name, when it is time, before anybody asks
// whether it can sell.
func (s *Shop) hear(ctx context.Context) {
	if !s.askable() {
		return
	}
	if _, err := s.shops(ctx); err != nil {
		return // the round says it
	}
	if by := s.keys.of(s.here()); by != nil {
		s.keep(ctx, by)
	}
}

// fits returns the numbers of the shops whose keys signed a message, as far as we have files of them.
func (s *Shop) fits(m *message, sets []files) (numbers []int64) {
	for _, by := range s.keys.signers() {
		if held := by.held.Load(); held != nil && slices.Contains(sets, s.settings.filesOf(by.shop)) && held.signed(m) {
			numbers = append(numbers, by.shop.Number)
		}
	}
	return numbers
}

// askAll reads the keys of all shops again that a message can be from: a key can change at any
// time. For the files of each shop it returns ErrNotFromPing when we have the newest keys, as far
// as we may ask, and else why we cannot tell.
func (s *Shop) askAll(ctx context.Context, sets []files) map[files]error {
	var unlisted error
	if len(s.keys.signers()) == 0 { // the first round has not been there yet
		_, unlisted = s.shops(ctx)
	}
	said := map[files]error{}
	for _, f := range sets {
		_, noKey := f.key()
		here := s.settings.named() && f == s.settings.filesOf(s.here())
		switch {
		case errors.Is(noKey, errNoFile) && !here:
			said[f] = errNoWay // of this one we have only the secret
		case noKey != nil:
			said[f] = noKey
		case unlisted != nil:
			said[f] = unlisted
		case here:
			said[f] = errNoKeys
		default:
			said[f] = errNoWay // files of a shop that we never had
		}
	}
	signers := slices.DeleteFunc(s.keys.signers(), func(by *signer) bool {
		f := s.settings.filesOf(by.shop)
		_, noKey := f.key()
		return noKey != nil || !slices.Contains(sets, f)
	})
	failed := make([]error, len(signers))
	var all sync.WaitGroup
	for i, by := range signers {
		// Whoever sent the message can hang up. The one question of this minute is not his to take away.
		all.Go(func() { failed[i] = s.learn(context.WithoutCancel(ctx), by, 0) })
	}
	all.Wait()
	sure := map[files]bool{}
	for i, by := range signers {
		f := s.settings.filesOf(by.shop)
		if was, ok := sure[f]; ok && !was { // two shops can have the same files
			continue
		}
		if sure[f] = failed[i] == nil; sure[f] {
			said[f] = ErrNotFromPing
		} else {
			said[f] = failed[i]
		}
	}
	return said
}
