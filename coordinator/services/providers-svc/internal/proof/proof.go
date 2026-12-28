// Package proof checks what a computer shows of itself and signs the pass of a room: the service's part of
// docs/contracts/room-v1.md (docs/adr/0021).
//
// Nothing uses it yet: main makes no Office, and its routes are mounted nowhere.
//
// Nobody gets a level above standard. A proof counts only when a prover of this package has checked it, there
// is none, and no caller can bring one: the field and the methods are not exported. The made-up one of the tests
// is in a test file and so in no program.
package proof

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/room"
)

const (
	// challengeLasts is how long a computer may take to answer a challenge.
	challengeLasts = 2 * time.Minute
	// kept is how long we can say which computer had which room, after its last pass.
	kept = 30 * 24 * time.Hour
)

// The refusals of the contract, section 5. Only Later is not final.
var (
	ErrBadAsk    = errors.New("this is no question for a pass")
	ErrNoRun     = errors.New("this computer does not have this run")
	ErrRefused   = errors.New("the proof does not show what it has to")
	ErrOtherRoom = errors.New("this run has a room with another key or level")
	ErrRoomOver  = errors.New("the room was not renewed in time")
	// ErrOldChallenge: asked again with a new one, the same proof may be good.
	ErrOldChallenge = errors.New("the challenge was used, or is older than two minutes")
)

// shown is what a good proof has shown.
type shown struct {
	level   room.Level
	version string // of our program, from the proof
}

// refused is a proof that is not good. why is written down for whoever looks at it, so it holds nothing of the
// proof itself.
type refused struct{ why string }

func (r refused) Error() string { return "the proof is refused: " + r.why }

// prover checks one kind of proof. The proof has to cover bound. An error that is not refused says nothing
// about the proof: the computer asks again.
type prover interface {
	check(ctx context.Context, providerID string, evidence []byte, bound [32]byte) (shown, error)
}

// provers are the kinds of proof that we can check. A real one is added here and nowhere else.
func provers() map[string]prover { return nil }

// Runs says what a computer works on. Whoever keeps the orders implements it.
type Runs interface {
	// Order returns the order of a run that this computer has now, or ErrNoRun.
	Order(ctx context.Context, providerID, run string) (string, error)
}

// Providers is the part of store.Store that is needed here.
type Providers interface {
	GetProvider(ctx context.Context, id string) (*store.Provider, error)
}

// Ask is the question for a pass.
type Ask struct {
	Room    []byte // the public key of the room
	Version string // of our program, three numbers
	Proof   *Proof
}

// Proof is what the hardware or the system of a computer says about it.
type Proof struct {
	Kind      string
	Challenge []byte
	Evidence  []byte
}

// Office gives out passes.
type Office struct {
	runs      Runs
	providers Providers
	records   Records
	signer    *Signer
	provers   map[string]prover
	now       func() time.Time
}

// New returns an office that gives the level standard and no other.
func New(runs Runs, providers Providers, records Records, signer *Signer) *Office {
	return &Office{runs: runs, providers: providers, records: records, signer: signer, provers: provers(), now: time.Now}
}

var runRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Challenge returns 32 random bytes that a proof for this run has to cover. It takes the place of an earlier one.
func (o *Office) Challenge(ctx context.Context, providerID, run string) ([]byte, error) {
	if _, err := o.order(ctx, providerID, run); err != nil {
		return nil, err
	}
	challenge := make([]byte, 32)
	_, _ = rand.Read(challenge) // it never fails
	return challenge, o.records.Challenge(ctx, providerID, run, sha256.Sum256(challenge), o.now())
}

// Pass signs a pass for the room of a run, or renews it.
func (o *Office) Pass(ctx context.Context, providerID, run string, ask Ask) (string, error) {
	version, ok := store.ParseVersion(ask.Version)
	if len(ask.Room) != 32 || !ok {
		return "", ErrBadAsk
	}
	order, err := o.order(ctx, providerID, run)
	if err != nil {
		return "", err
	}
	computer, err := o.providers.GetProvider(ctx, providerID)
	if err != nil {
		return "", fmt.Errorf("the computer of a room: %w", err)
	}
	if computer.Stopped() || computer.Removed() {
		return "", ErrNoRun
	}
	is := shown{level: room.Standard, version: ask.Version}
	if ask.Proof != nil {
		if is, err = o.check(ctx, providerID, run, ask); err != nil {
			return "", err
		}
		if proven, ok := store.ParseVersion(is.version); !ok || proven.Compare(version) != 0 {
			return "", fmt.Errorf("%w: it is of another version than the question", ErrRefused)
		}
	}
	now := o.now().Truncate(time.Second)
	pass := room.Pass{
		ID: newID(), From: now, Until: now.Add(room.Longest), Order: order, Run: run,
		Level: is.level, Checked: computer.Trusted(), Version: is.version, Room: ask.Room,
	}
	// Signed first: a room is not kept when we have no key to sign for it. The text goes out only when it is kept.
	text, err := o.signer.Sign(pass)
	if err != nil {
		return "", err
	}
	if err := o.records.Keep(ctx, providerID, pass); err != nil {
		return "", err
	}
	return text, nil
}

func (o *Office) order(ctx context.Context, providerID, run string) (string, error) {
	if !runRe.MatchString(run) {
		return "", ErrNoRun
	}
	return o.runs.Order(ctx, providerID, run)
}

func (o *Office) check(ctx context.Context, providerID, run string, ask Ask) (shown, error) {
	p := *ask.Proof
	by, known := o.provers[p.Kind]
	if !known {
		return shown{}, fmt.Errorf("%w: it is of a kind that we cannot check", ErrRefused)
	}
	// Used before it is looked at, so that nobody tries twice with one.
	fresh, err := o.records.Use(ctx, providerID, run, sha256.Sum256(p.Challenge), o.now().Add(-challengeLasts))
	if err != nil {
		return shown{}, err
	}
	if !fresh {
		return shown{}, ErrOldChallenge
	}
	is, err := by.check(ctx, providerID, p.Evidence, binding(p.Challenge, run, ask.Room))
	if no, ok := errors.AsType[refused](err); ok {
		if err := o.records.Refused(ctx, providerID, p.Kind, no.why, o.now()); err != nil {
			return shown{}, err
		}
		return shown{}, ErrRefused
	}
	if err != nil {
		return shown{}, fmt.Errorf("a proof of the kind %q: %w", p.Kind, err)
	}
	if !is.level.AtLeast(room.Sealed) {
		return shown{}, ErrRefused
	}
	return is, o.records.Shown(ctx, providerID, p.Kind, is, o.now())
}

// binding is what a proof has to cover: contract, section 5.
func binding(challenge []byte, run string, key []byte) [32]byte {
	return sha256.Sum256(slices.Concat([]byte("iogrid proof 1\x00"), challenge, []byte(run), key))
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails
	return hex.EncodeToString(b[:])
}
