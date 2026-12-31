package proof

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/room"
)

const (
	anOrder = "0123456789abcdef0123456789abcdef"
	aRun    = "00112233445566778899aabbccddeeff"
	another = "ffeeddccbbaa99887766554433221100"
)

// maker is a made-up maker of computers: its key signs what a computer is. It is in this test and nowhere else.
var maker = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))

type madeUpProof struct {
	Level     room.Level `json:"level"`
	Version   string     `json:"version"`
	Signature []byte     `json:"signature"`
}

func (p madeUpProof) signed(bound [32]byte) []byte {
	return append(bound[:], string(p.Level)+" "+p.Version...)
}

func prove(by ed25519.PrivateKey, level room.Level, version string, bound [32]byte) []byte {
	p := madeUpProof{Level: level, Version: version}
	p.Signature = ed25519.Sign(by, p.signed(bound))
	raw, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return raw
}

type madeUpProver struct{ away error }

func (m madeUpProver) check(_ context.Context, _ string, evidence []byte, bound [32]byte) (shown, error) {
	if m.away != nil {
		return shown{}, m.away
	}
	var p madeUpProof
	if err := json.Unmarshal(evidence, &p); err != nil {
		return shown{}, refused{"it cannot be read"}
	}
	if !ed25519.Verify(maker.Public().(ed25519.PublicKey), p.signed(bound), p.Signature) {
		return shown{}, refused{"its maker has not signed it for this room"}
	}
	return shown{p.Level, p.Version}, nil
}

// runs are the orders by computer and run.
type runs map[[2]string]string

func (r runs) Order(_ context.Context, providerID, run string) (string, error) {
	if order, ok := r[[2]string{providerID, run}]; ok {
		return order, nil
	}
	return "", ErrNoRun
}

type bench struct {
	*Office
	runs     runs
	store    store.Store
	memory   *memory
	at       time.Time
	computer string
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{runs: runs{}, store: store.NewInMemory(), memory: newMemory(), at: time.Now().Truncate(time.Second)}
	p := &store.Provider{OwnerUserID: uuid.NewString(), PublicKey: []byte("a key"), Status: store.StatusActive}
	if err := b.store.CreateProvider(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	b.computer = p.ID
	b.runs[[2]string{p.ID, aRun}] = anOrder
	signer, _ := newSigner(t)
	b.Office = New(b.runs, b.store, b.memory, signer)
	b.now = func() time.Time { return b.at }
	return b
}

var roomKey = bytes.Repeat([]byte{4}, 32)

func (b *bench) ask(t *testing.T, ask Ask) (room.Pass, error) {
	t.Helper()
	text, err := b.Pass(t.Context(), b.computer, aRun, ask)
	if err != nil {
		return room.Pass{}, err
	}
	p, err := b.signer.Public().Check(text, room.Needs{Order: anOrder, Run: aRun, Room: ask.Room}, b.at)
	if err != nil {
		t.Fatalf("our own pass: %v", err)
	}
	return p, nil
}

// proven is a question with a proof for a new challenge.
func (b *bench) proven(t *testing.T, level room.Level, version string) Ask {
	t.Helper()
	challenge, err := b.Challenge(t.Context(), b.computer, aRun)
	if err != nil {
		t.Fatal(err)
	}
	evidence := prove(maker, level, version, binding(challenge, aRun, roomKey))
	return Ask{Room: roomKey, Version: "0.1.10", Proof: &Proof{"made-up", challenge, evidence}}
}

func (b *bench) want(t *testing.T, ask Ask, want error) {
	t.Helper()
	if p, err := b.ask(t, ask); !errors.Is(err, want) {
		t.Errorf("the answer is %+v, %v, want %v", p, err, want)
	}
}

// As the program is, nobody gets more than standard, whatever is shown.
func TestNobodyGetsMoreThanStandard(t *testing.T) {
	b := newBench(t)
	if len(b.provers) != 0 {
		t.Fatalf("there is a prover: %v. Is a real computer measured? docs/adr/0022", b.provers)
	}
	b.want(t, b.proven(t, room.Sealed, "0.1.10"), ErrRefused)
	p, err := b.ask(t, Ask{Room: roomKey, Version: "0.1.10"})
	if err != nil || p.Level != room.Standard || p.Checked || p.Version != "0.1.10" || p.Until.Sub(p.From) != 10*time.Minute {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestPass_ALevelComesFromAProof(t *testing.T) {
	b := newBench(t)
	b.provers = map[string]prover{"made-up": madeUpProver{}}
	p, err := b.ask(t, b.proven(t, room.Sealed, "0.1.10"))
	if err != nil || p.Level != room.Sealed || p.Version != "0.1.10" {
		t.Fatalf("%+v, %v", p, err)
	}
	if got := b.memory.proofs[b.computer]; got != "made-up: sealed" {
		t.Errorf("written down is %q", got)
	}
	// It is renewed with a new proof, and never without one.
	b.at = b.at.Add(5 * time.Minute)
	b.want(t, b.proven(t, room.Sealed, "0.1.10"), nil)
	b.want(t, Ask{Room: roomKey, Version: "0.1.10"}, ErrOtherRoom)
	b.want(t, b.proven(t, room.EncryptedMemory, "0.1.10"), ErrOtherRoom)
}

func TestPass_ProofsThatAreNone(t *testing.T) {
	stranger := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{8}, 32))
	for name, c := range map[string]struct {
		change  func(*Ask)
		want    error
		written string // what is kept about the computer
	}{
		"signed by somebody else": {func(a *Ask) {
			a.Proof.Evidence = prove(stranger, room.Sealed, "0.1.10", binding(a.Proof.Challenge, aRun, roomKey))
		}, ErrRefused, "made-up: refused, its maker has not signed it for this room"},
		"for another run": {func(a *Ask) {
			a.Proof.Evidence = prove(maker, room.Sealed, "0.1.10", binding(a.Proof.Challenge, another, roomKey))
		}, ErrRefused, "made-up: refused, its maker has not signed it for this room"},
		"for another key": {func(a *Ask) { a.Room = bytes.Repeat([]byte{5}, 32) },
			ErrRefused, "made-up: refused, its maker has not signed it for this room"},
		"no proof at all": {func(a *Ask) { a.Proof.Evidence = nil }, ErrRefused, "made-up: refused, it cannot be read"},
		"it says standard": {func(a *Ask) {
			a.Proof.Evidence = prove(maker, room.Standard, "0.1.10", binding(a.Proof.Challenge, aRun, roomKey))
		}, ErrRefused, ""},
		"it says a level that nobody knows": {func(a *Ask) {
			a.Proof.Evidence = prove(maker, "best", "0.1.10", binding(a.Proof.Challenge, aRun, roomKey))
		}, ErrRefused, ""},
		"the question names another version": {func(a *Ask) { a.Version = "0.1.11" }, ErrRefused, "made-up: sealed"},
		"of a kind that we cannot check":     {func(a *Ask) { a.Proof.Kind = "x" }, ErrRefused, ""},
		"a challenge that nobody made":       {func(a *Ask) { a.Proof.Challenge = make([]byte, 32) }, ErrOldChallenge, ""},
		"without a challenge":                {func(a *Ask) { a.Proof.Challenge = nil }, ErrOldChallenge, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.provers = map[string]prover{"made-up": madeUpProver{}}
			ask := b.proven(t, room.Sealed, "0.1.10")
			c.change(&ask)
			b.want(t, ask, c.want)
			if got := b.memory.proofs[b.computer]; got != c.written {
				t.Errorf("written down is %q, want %q", got, c.written)
			}
			if len(b.memory.rooms) != 0 {
				t.Errorf("there is a room: %+v", b.memory.rooms)
			}
		})
	}
}

func TestPass_AProofIsGoodOnceAndForTwoMinutes(t *testing.T) {
	b := newBench(t)
	b.provers = map[string]prover{"made-up": madeUpProver{}}
	ask := b.proven(t, room.Sealed, "0.1.10")
	b.want(t, ask, nil)
	b.want(t, ask, ErrOldChallenge)
	ask = b.proven(t, room.Sealed, "0.1.10")
	b.at = b.at.Add(challengeLasts)
	b.want(t, ask, ErrOldChallenge)
}

// When the maker of a computer does not answer us, that says nothing about the computer.
func TestPass_AProofThatCannotBeCheckedNow(t *testing.T) {
	b := newBench(t)
	away := errors.New("the maker does not answer")
	b.provers = map[string]prover{"made-up": madeUpProver{away}}
	b.want(t, b.proven(t, room.Sealed, "0.1.10"), away)
	if got := b.memory.proofs[b.computer]; got != "" {
		t.Errorf("written down is %q", got)
	}
}

func TestPass_SaysWhetherTheOwnerIsChecked(t *testing.T) {
	b := newBench(t)
	for _, checked := range []bool{true, false} {
		if _, err := b.store.SetBuildTrust(t.Context(), b.computer, checked, uuid.NewString(), "looked at", time.Time{}); err != nil {
			t.Fatal(err)
		}
		if p, err := b.ask(t, Ask{Room: roomKey, Version: "0.1.10"}); err != nil || p.Checked != checked || p.Level != room.Standard {
			t.Errorf("%+v, %v, want checked: %v", p, err, checked)
		}
	}
}

func TestPass_OnlyForWhoHasTheRun(t *testing.T) {
	b := newBench(t)
	good := Ask{Room: roomKey, Version: "0.1.10"}
	for _, run := range []string{another, "", "../x"} {
		if _, err := b.Pass(t.Context(), b.computer, run, good); !errors.Is(err, ErrNoRun) {
			t.Errorf("run %q: %v", run, err)
		}
		if _, err := b.Challenge(t.Context(), b.computer, run); !errors.Is(err, ErrNoRun) {
			t.Errorf("a challenge for run %q: %v", run, err)
		}
	}
	other := uuid.NewString()
	if _, err := b.Pass(t.Context(), other, aRun, good); !errors.Is(err, ErrNoRun) {
		t.Errorf("another computer: %v", err)
	}
	b.want(t, good, nil)
	if err := b.store.DeactivateProvider(t.Context(), b.computer, "looked at"); err != nil {
		t.Fatal(err)
	}
	b.want(t, good, ErrNoRun)
}

func TestPass_QuestionsThatAreNone(t *testing.T) {
	b := newBench(t)
	for _, ask := range []Ask{
		{},
		{Room: roomKey},
		{Version: "0.1.10"},
		{Room: roomKey[:31], Version: "0.1.10"},
		{Room: roomKey, Version: "0.1.10-trial.2"},
	} {
		b.want(t, ask, ErrBadAsk)
	}
}

// Without a key to sign with, no room is kept that nobody has a pass for.
func TestPass_WithoutAKeyThereIsNoRoom(t *testing.T) {
	b := newBench(t)
	broken := errors.New("no key")
	b.signer.sign = func(room.Pass) (string, error) { return "", broken }
	b.want(t, Ask{Room: roomKey, Version: "0.1.10"}, broken)
	if len(b.memory.rooms) != 0 {
		t.Errorf("there is a room: %+v", b.memory.rooms)
	}
}

// The value that a proof covers is the one of the contract.
func TestBinding(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/room-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Bindings []struct{ Challenge, Run, Room, SHA256 string }
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Bindings) == 0 {
		t.Fatalf("%d bindings, %v", len(v.Bindings), err)
	}
	for _, b := range v.Bindings {
		challenge, _ := b64.DecodeString(b.Challenge)
		key, _ := b64.DecodeString(b.Room)
		if got := binding(challenge, b.Run, key); hex.EncodeToString(got[:]) != b.SHA256 {
			t.Errorf("%x, want %s", got, b.SHA256)
		}
	}
}
