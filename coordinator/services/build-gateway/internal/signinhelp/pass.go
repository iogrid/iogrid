package signinhelp

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// A pass is what an iPhone brings instead of a ticket (docs/contracts/sign-in-help-find-v1.md, section 3): the server of
// the app has seen Apple's proof that the app is real, and signs that. The bytes are the form, until when it is good, the
// seat, which is the same for the same app on the same iPhone, and the signature over all that.
const (
	passForm  = 1
	passWords = "door pass 1" // stand before the bytes that are signed
	seatAt    = 1 + 8
	signedTo  = seatAt + 32
	passBytes = signedTo + ed25519.SignatureSize // 140 letters
	// passFor is how long a pass may still be good. One that is good for longer is a mistake, or of somebody who has the key.
	passFor = 2 * time.Hour

	mostKeys = 2 // the second one while they change
	// phonesOfASeat may come with one seat while it stands in the list, which is seatStays, and never two within a day.
	// Two, because an iPhone makes a new key when its person clears what the app keeps. A Mac has five places and takes
	// three new iPhones a day (daemon/crates/sign-in-help/src/help.rs), so one seat leaves room there for others.
	phonesOfASeat = 2
	seatStays     = 30 * 24 * time.Hour
	// seatsADay may be new within a day when no setting says something else.
	seatsADay = 100
)

// What a question brings.
const (
	aTicket = "ticket"
	aPass   = "pass"
)

// What becomes of a ticket or a pass. The answer to all but good is the same, so only our own numbers say which it was.
const (
	good         = "good"
	refused      = "refused" // a ticket: wrong, over or used up
	badLength    = "length"  // from here on a pass: not 140 letters of base64url
	badForm      = "form"
	badSignature = "signature" // of none of our keys
	badTime      = "time"      // over, or good for too long
	seatLocked   = "locked"
	seatOften    = "often" // too many questions with its seat in a minute
	seatFull     = "seat"  // too many iPhones have come with its seat, or one within a day
	dayFull      = "day"   // too many new seats have come in a day
	notKnown     = "failed"
)

var brought = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "iogrid",
	Name:      "help_find_brought_total",
	Help: "The old tickets and the passes with which iPhones look for a Mac, by the step that refused them, or good " +
		"(docs/operator/passes-for-a-mac.md).",
}, []string{"what", "step"})

// Passes says which ones ioGrid takes: those of these keys, as long as fewer than NewSeats came in a day.
type Passes struct {
	Keys     []ed25519.PublicKey
	NewSeats int
}

// testKeys are the public keys of testdata/passes.json. Other people have their private halves.
var testKeys = []string{"6kpsY-KcUgq-9VB7Ey7F-ZVHdq6-vnuSQh7qaRRG0iw", "E5j2LG0aRXxRumpLXz29L2n8qTIWIY3ImX5Ba9F9k8o"}

// smallOrder are the eight points of the curve for which anybody can write a signature, in all their texts. The highest bit
// is left out: with it or without it, it is one of the eight. A row of zeros, as in a setting that nobody has filled in, is
// one too.
var smallOrder = []string{
	"0000000000000000000000000000000000000000000000000000000000000000",
	"0100000000000000000000000000000000000000000000000000000000000000",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", // the first one again, and
	"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", // the second one
}

// anybodySigns says whether a signature for this key needs no private half.
func anybodySigns(key ed25519.PublicKey) bool {
	b := slices.Clone(key)
	b[len(b)-1] &= 0x7f
	return slices.Contains(smallOrder, hex.EncodeToString(b))
}

// ReadPassKeys reads the setting with the public keys: one or two, 43 letters of base64url each, with a space between
// them. An error says nothing of what stands there: somebody may have put the private one there.
func ReadPassKeys(setting string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for i, text := range strings.Fields(setting) {
		key := ed25519.PublicKey(raw(text, ed25519.PublicKeySize))
		switch {
		case i == mostKeys:
			return nil, fmt.Errorf("there are more than %d keys", mostKeys)
		case key == nil:
			return nil, fmt.Errorf("key %d is not 43 letters of base64url", i+1)
		case slices.Contains(testKeys, text):
			return nil, fmt.Errorf("key %d is one of our tests, and other people can sign with it", i+1)
		case anybodySigns(key):
			return nil, fmt.Errorf("key %d is one with which everybody can sign, as a row of zeros is", i+1)
		case slices.ContainsFunc(keys, func(k ed25519.PublicKey) bool { return k.Equal(key) }):
			return nil, fmt.Errorf("key %d stands there twice", i+1)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// ReadNewSeats reads the setting with the number of new seats that a day takes.
func ReadNewSeats(setting string) (int, error) {
	if setting == "" {
		return seatsADay, nil
	}
	n, err := strconv.Atoi(setting)
	if err != nil || n < 1 {
		return 0, errors.New("it is not a whole number from 1 up")
	}
	return n, nil
}

// seat returns the SHA-256 of the seat of a good pass, or nil and the step at which it was refused.
func (p Passes) seat(pass string, now time.Time) (*Hash, string) {
	b := raw(pass, passBytes)
	if b == nil {
		return nil, badLength
	}
	if b[0] != passForm {
		return nil, badForm
	}
	signed := append([]byte(passWords), b[:signedTo]...)
	if !slices.ContainsFunc(p.Keys, func(key ed25519.PublicKey) bool { return ed25519.Verify(key, signed, b[signedTo:]) }) {
		return nil, badSignature
	}
	until, at := binary.BigEndian.Uint64(b[1:seatAt]), uint64(now.Unix()) //nolint:gosec // it is not negative
	if until <= at || until-at > uint64(passFor/time.Second) {
		return nil, badTime
	}
	sum := Hash(sha256.Sum256(b[seatAt:signedTo]))
	return &sum, good
}
