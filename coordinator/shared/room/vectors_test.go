package room

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
	"time"
)

// vectors is docs/contracts/room-v1/vectors.json. The tests in Rust and TypeScript read the same file.
type vectors struct {
	About     string     `json:"about"`
	Keys      Keys       `json:"keys"`
	Bindings  []binding  `json:"bindings"`
	Passes    []aPass    `json:"passes"`
	Envelopes []envelope `json:"envelopes"`
	Changed   []changed  `json:"changed"`
	// CannotClose are public keys for which nobody may close anything: with them everybody knows the secret.
	CannotClose []string `json:"cannot_close"`
}

type binding struct {
	Challenge string `json:"challenge"`
	Run       string `json:"run"`
	Room      string `json:"room"`
	SHA256    string `json:"sha256"`
}

type aPass struct {
	Name  string `json:"name"`
	Now   int64  `json:"now"`
	Needs needs  `json:"needs"`
	Pass  string `json:"pass"`
	// Refused is a word of the contract, or empty: the pass is good.
	Refused string `json:"refused"`
}

type needs struct {
	Order   string `json:"order"`
	Run     string `json:"run,omitempty"`
	Room    string `json:"room,omitempty"`
	Level   Level  `json:"level,omitempty"`
	Checked bool   `json:"checked,omitempty"`
	Version string `json:"version,omitempty"`
}

// envelope is one that opens with this key, for this run and pass, or for this order.
type envelope struct {
	Name       string `json:"name"`
	MadeBy     string `json:"made_by"`
	PrivateKey string `json:"private_key"`
	Run        string `json:"run,omitempty"`
	Pass       string `json:"pass,omitempty"`
	// Kind is "key" for the key of an order, and else empty.
	Kind     string `json:"kind,omitempty"`
	Order    string `json:"order,omitempty"`
	Length   int    `json:"length"`
	SHA256   string `json:"sha256"`
	Envelope string `json:"envelope"`
}

// changed is one that must not open where the good one of the name Of does. It is another envelope, or the
// parts Take of the good one, each from a byte up to another; Flip then turns one bit of the byte there.
type changed struct {
	Name     string   `json:"name"`
	Of       string   `json:"of"`
	Envelope string   `json:"envelope,omitempty"`
	Take     [][2]int `json:"take,omitempty"`
	Flip     *int     `json:"flip,omitempty"`
}

const vectorsPath = "../../../docs/contracts/room-v1/vectors.json"

func readVectors(t *testing.T) vectors {
	t.Helper()
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Passes) == 0 || len(v.Envelopes) == 0 || len(v.Changed) == 0 || len(v.CannotClose) == 0 {
		t.Fatal("a list of the vectors is empty")
	}
	return v
}

func bytesOf(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return b
}

func (n needs) read(t *testing.T) Needs {
	return Needs{Order: n.Order, Run: n.Run, Room: bytesOf(t, n.Room), Level: n.Level, Checked: n.Checked, Version: n.Version}
}

// Every door gives the same answer to the same pass.
func TestVectors_Passes(t *testing.T) {
	v := readVectors(t)
	for _, c := range v.Passes {
		p, err := v.Keys.Check(c.Pass, c.Needs.read(t), time.Unix(c.Now, 0))
		var refused Refusal
		if err != nil && !errors.As(err, &refused) {
			t.Errorf("%s: %v is no refusal", c.Name, err)
		}
		if string(refused) != c.Refused {
			t.Errorf("%s: refused with %q, want %q", c.Name, refused, c.Refused)
		}
		if err == nil && (p.text != c.Pass || p.Order != c.Needs.Order) {
			t.Errorf("%s: %+v", c.Name, p)
		}
	}
}

// open is what the room does, in Rust. It is here for the tests alone: no program of ours in Go opens one.
func open(raw []byte, mark, info string, which, private []byte) ([]byte, error) {
	const headSize = 8 + 32 + 32
	if len(raw) < headSize || string(raw[:8]) != mark || !bytes.Equal(raw[8:40], which) {
		return nil, errors.New("for somebody else")
	}
	key, err := hpke.DHKEM(ecdh.X25519()).NewPrivateKey(private)
	if err != nil {
		return nil, err
	}
	r, err := hpke.NewRecipient(raw[40:headSize], key, hpke.HKDFSHA256(), hpke.AES256GCM(), slices.Concat([]byte(info), which))
	if err != nil {
		return nil, err
	}
	var content []byte
	for rest, first := raw[headSize:], true; first || len(rest) > 0; first = false {
		piece, place := rest, []byte{last}
		if len(rest) > pieceSize+16 {
			piece, place = rest[:pieceSize+16], []byte{more}
		}
		rest = rest[len(piece):]
		plain, err := r.Open(place, piece)
		if err != nil {
			return nil, err
		}
		if len(plain) == 0 && !first {
			return nil, errors.New("an empty piece at the end")
		}
		content = append(content, plain...)
	}
	return content, nil
}

// openAs opens raw as the envelope e says.
func (e envelope) openAs(t *testing.T, raw []byte) ([]byte, error) {
	t.Helper()
	private := bytesOf(t, e.PrivateKey)
	if e.Order != "" {
		key, err := ecdh.X25519().NewPrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		return open(raw, markOrder, infoOrder+e.Order, key.PublicKey().Bytes(), private)
	}
	sum := sha256.Sum256([]byte(e.Pass))
	if e.Kind == "key" {
		return open(raw, markKey, infoKey+e.Run, sum[:], private)
	}
	return open(raw, markRoom, infoRoom+e.Run, sum[:], private)
}

func (c changed) bytes(t *testing.T, good []byte) []byte {
	t.Helper()
	if c.Envelope != "" {
		return bytesOf(t, c.Envelope)
	}
	var raw []byte
	for _, part := range c.Take {
		raw = append(raw, good[part[0]:part[1]]...)
	}
	if c.Flip != nil {
		raw[*c.Flip] ^= 1
	}
	if bytes.Equal(raw, good) {
		t.Fatalf("%s: nothing is changed", c.Name)
	}
	return raw
}

func TestVectors_Envelopes(t *testing.T) {
	v := readVectors(t)
	good := map[string]envelope{}
	makers := map[string]bool{}
	for _, e := range v.Envelopes {
		good[e.Name], makers[e.MadeBy] = e, true
		content, err := e.openAs(t, bytesOf(t, e.Envelope))
		sum := sha256.Sum256(content)
		if err != nil || len(content) != e.Length || hex.EncodeToString(sum[:]) != e.SHA256 {
			t.Errorf("%s, made by %s: %d bytes, %v", e.Name, e.MadeBy, len(content), err)
		}
	}
	for _, maker := range []string{"go", "rust", "typescript"} {
		if !makers[maker] {
			t.Errorf("no envelope was made by %s", maker)
		}
	}
	for _, c := range v.Changed {
		e, known := good[c.Of]
		if !known {
			t.Fatalf("%s: there is no envelope %q", c.Name, c.Of)
		}
		if content, err := e.openAs(t, c.bytes(t, bytesOf(t, e.Envelope))); err == nil {
			t.Errorf("%s: it opens, %d bytes", c.Name, len(content))
		}
	}
}

func TestVectors_NobodyClosesForAWeakKey(t *testing.T) {
	for _, weak := range readVectors(t).CannotClose {
		p := Pass{Run: aRun, Room: bytesOf(t, weak), text: "checked"}
		if err := p.Close(io.Discard, bytes.NewReader([]byte("content"))); err == nil {
			t.Errorf("an envelope was closed for the key %s", weak)
		}
		if err := CloseForOrder(io.Discard, bytes.NewReader([]byte("content")), anOrder, bytesOf(t, weak)); err == nil {
			t.Errorf("an envelope was closed for the key %s of an order", weak)
		}
	}
}
