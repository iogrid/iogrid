// Package room is the shared half of docs/contracts/room-v1.md for everybody who decides something by
// the pass of a room: a door checks it by itself, and whoever sends content closes it for that room.
//
// It has the standard library and nothing else: Ed25519 (crypto/ed25519) and HPKE (crypto/hpke). The
// text form of a pass is that of RFC 7515, but a door chooses nothing by it: the head has to be the
// bytes that we write, so there is no algorithm to talk it into.
//
// Nothing here opens an envelope. Only the room can, in daemon/crates/pass.
package room

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Level says what a computer has shown of itself. Each one includes those before it.
type Level string

// The levels, from the lowest to the highest. Contract, section 2.
const (
	Standard        Level = "standard" // it has shown nothing
	Sealed          Level = "sealed"
	EncryptedMemory Level = "encrypted-memory"
)

var levels = []Level{Standard, Sealed, EncryptedMemory}

// AtLeast is false for each word that is no level, on either side.
func (l Level) AtLeast(needed Level) bool {
	need := slices.Index(levels, needed)
	return need >= 0 && slices.Index(levels, l) >= need
}

const (
	// Longest is how long a pass is good at most.
	Longest = 10 * time.Minute
	// ahead is how far the clock of a door may be behind ours.
	ahead = 60 * time.Second

	issuer  = "iogrid"
	keySize = 32
	// headBefore and headAfter stand around the id of the key: contract, section 4.
	headBefore = `{"alg":"EdDSA","kid":"`
	headAfter  = `","typ":"iogrid-pass+jwt"}`
	longest    = 2048
)

// Refusal is why a door does not take a pass: one word of the contract, the same in every language.
type Refusal string

// The refusals, in the order in which a door looks. Contract, section 4.
const (
	Form       Refusal = "form"
	Signature  Refusal = "signature"
	Early      Refusal = "early"
	Old        Refusal = "old"
	OtherOrder Refusal = "order"
	OtherRun   Refusal = "run"
	OtherKey   Refusal = "key"
	LowLevel   Refusal = "level"
	NotChecked Refusal = "checked"
	LowVersion Refusal = "version"
)

func (r Refusal) Error() string { return "room: the pass is refused: " + string(r) }

// Pass is what we say about the room of one run.
type Pass struct {
	ID          string
	From, Until time.Time
	Order, Run  string
	Level       Level
	// Checked: ioGrid knows the person who owns the computer. It says nothing about the computer.
	Checked bool
	// Version of our program there. At the level Standard it is only what the computer says.
	Version string
	Room    []byte // the public key of the room

	// text is what was checked. Without it nothing can be closed for this pass.
	text string
}

// Needs is what a door asks of a pass. Order is always compared; what is empty of the others is not asked.
type Needs struct {
	Order   string
	Run     string
	Room    []byte
	Level   Level
	Checked bool
	Version string
}

type body struct {
	Issuer  string `json:"iss"`
	ID      string `json:"jti"`
	From    int64  `json:"iat"`
	Until   int64  `json:"exp"`
	Order   string `json:"order"`
	Run     string `json:"run"`
	Level   Level  `json:"level"`
	Checked *bool  `json:"checked"`
	Version string `json:"version"`
	Room    string `json:"room"`
}

var (
	idRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	b64  = base64.RawURLEncoding.Strict()

	// fields are the names of a body. All are needed.
	fields = []string{"iss", "jti", "iat", "exp", "order", "run", "level", "checked", "version", "room"}
)

// decode reads base64url, and there is one way to write each value. The library passes over line ends, also when
// it is strict. Then one pass would have many texts, and an envelope be closed for one that no room has.
func decode(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("room: a line end in base64url")
	}
	return b64.DecodeString(s)
}

// Check returns the pass if one of our keys has signed it and it is what the door needs now. The error is
// a Refusal.
func (k Keys) Check(text string, needs Needs, now time.Time) (Pass, error) {
	p, err := k.read(text)
	if err != nil {
		return Pass{}, err
	}
	switch {
	case now.Before(p.From.Add(-ahead)):
		return Pass{}, Early
	case !now.Before(p.Until):
		return Pass{}, Old
	case p.Order != needs.Order:
		return Pass{}, OtherOrder
	case needs.Run != "" && p.Run != needs.Run:
		return Pass{}, OtherRun
	case len(needs.Room) > 0 && !slices.Equal(p.Room, needs.Room):
		return Pass{}, OtherKey
	case needs.Level != "" && !p.Level.AtLeast(needs.Level):
		return Pass{}, LowLevel
	case needs.Checked && !p.Checked:
		return Pass{}, NotChecked
	}
	if needs.Version != "" {
		need, ok := parseVersion(needs.Version)
		if have, _ := parseVersion(p.Version); !ok || slices.Compare(have[:], need[:]) < 0 {
			return Pass{}, LowVersion
		}
	}
	return p, nil
}

// read reads the body only when the signature is good.
func (k Keys) read(text string) (Pass, error) {
	keyID, signature, ok := split(text)
	if !ok {
		return Pass{}, Form
	}
	signed := text[:strings.LastIndexByte(text, '.')]
	if key, known := k.byID[keyID]; !known || !ed25519.Verify(key, []byte(signed), signature) {
		return Pass{}, Signature
	}
	raw, err := decode(signed[strings.IndexByte(signed, '.')+1:])
	if err != nil {
		return Pass{}, Form
	}
	p, ok := parse(raw)
	if !ok {
		return Pass{}, Form
	}
	p.text = text
	return p, nil
}

// split returns the id of the key and the signature of a text that looks like a pass.
func split(text string) (keyID string, signature []byte, ok bool) {
	parts := strings.Split(text, ".")
	if len(text) > longest || len(parts) != 3 {
		return "", nil, false
	}
	head, err := decode(parts[0])
	if err != nil {
		return "", nil, false
	}
	keyID, before := strings.CutPrefix(string(head), headBefore)
	keyID, after := strings.CutSuffix(keyID, headAfter)
	if id, err := decode(keyID); !before || !after || err != nil || len(id) != keySize {
		return "", nil, false
	}
	signature, err = decode(parts[2])
	return keyID, signature, err == nil && len(signature) == ed25519.SignatureSize
}

// known returns the fields of a body, each as it is written. The library reads more than the other languages do:
// ORDER for order, the last one of a field that comes twice, and bytes that are no text.
func known(raw []byte) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, false
	}
	read := json.NewDecoder(bytes.NewReader(raw))
	if first, err := read.Token(); err != nil || first != json.Delim('{') {
		return nil, false
	}
	all := map[string]json.RawMessage{}
	for read.More() {
		token, err := read.Token()
		var value json.RawMessage
		if err != nil || read.Decode(&value) != nil {
			return nil, false
		}
		name, _ := token.(string)
		if _, twice := all[name]; twice {
			return nil, false
		}
		if slices.Contains(fields, name) {
			all[name] = value
		}
	}
	return all, len(all) == len(fields)
}

func parse(raw []byte) (Pass, bool) {
	known, ok := known(raw)
	if !ok {
		return Pass{}, false
	}
	var b body
	if raw, err := json.Marshal(known); err != nil || json.Unmarshal(raw, &b) != nil {
		return Pass{}, false
	}
	key, err := decode(b.Room)
	_, version := parseVersion(b.Version)
	if err != nil || len(key) != keySize || !version || b.Issuer != issuer || b.Checked == nil || !b.Level.AtLeast(Standard) ||
		!idRe.MatchString(b.ID) || !idRe.MatchString(b.Order) || !idRe.MatchString(b.Run) ||
		b.From <= 0 || b.Until <= b.From || b.Until-b.From > int64(Longest/time.Second) {
		return Pass{}, false
	}
	return Pass{
		ID: b.ID, From: time.Unix(b.From, 0).UTC(), Until: time.Unix(b.Until, 0).UTC(), Order: b.Order, Run: b.Run,
		Level: b.Level, Checked: *b.Checked, Version: b.Version, Room: key,
	}, true
}

// Sign writes a pass. It is for the one service that has the key, and refuses what no door would take.
func Sign(p Pass, key ed25519.PrivateKey) (string, error) {
	raw, err := json.Marshal(body{
		Issuer: issuer, ID: p.ID, From: p.From.Unix(), Until: p.Until.Unix(), Order: p.Order, Run: p.Run,
		Level: p.Level, Checked: &p.Checked, Version: p.Version, Room: b64.EncodeToString(p.Room),
	})
	if err != nil {
		return "", err
	}
	if _, ok := parse(raw); !ok {
		return "", errors.New("room: this is no pass that a door would take")
	}
	return sign(raw, key), nil
}

func sign(body []byte, key ed25519.PrivateKey) string {
	public := key.Public().(ed25519.PublicKey)
	signed := b64.EncodeToString([]byte(headBefore+KeyID(public)+headAfter)) + "." + b64.EncodeToString(body)
	return signed + "." + b64.EncodeToString(ed25519.Sign(key, []byte(signed)))
}

// parseVersion reads "0.1.10", and nothing else.
func parseVersion(s string) (v [3]uint64, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) != len(v) {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 16)
		if err != nil || part != strconv.FormatUint(n, 10) {
			return v, false
		}
		v[i] = n
	}
	return v, true
}
