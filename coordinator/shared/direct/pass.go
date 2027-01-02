// Package direct is the shared half of docs/contracts/direct-v1.md: the pass that lets one door to one computer, and
// the receipt with which the door says what it owes.
//
// It has the standard library and nothing else. pass.go and receipt.go stand alone, for a module that wants to copy
// them. The same answers in every language: docs/contracts/direct-v1/vectors.json.
package direct

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// What a door may ask a computer for.
const (
	AI      = "ai"
	Program = "program"
	Build   = "build"
	Web     = "web"
)

const (
	// Longest is how long a pass is good at most.
	Longest = 10 * time.Minute
	// ahead is how far the clock of a reader may be behind ours. One that is ahead of ours loses these seconds at the end.
	ahead = 60 * time.Second

	issuer = "iogrid"
	// headBefore and headAfter stand around the id of the key: contract, section 2.
	headBefore = `{"alg":"EdDSA","kid":"`
	headAfter  = `","typ":"iogrid-direct+jwt"}`
	longest    = 2048
)

// Refusal is why a pass or a receipt is not taken: one word, the same in every language.
type Refusal string

// The refusals, in the order in which a reader looks.
const (
	Form      Refusal = "form"
	Signature Refusal = "signature"
	Early     Refusal = "early"
	Old       Refusal = "old"
)

func (r Refusal) Error() string { return "direct: refused: " + string(r) }

// Pass lets the door that holds the private half of From to the computer that holds the private half of To.
type Pass struct {
	JTI string // 32 hex; the number of the call in the ledger too
	// From and To are keys of WireGuard, Signs is the key of Ed25519 that receipts are signed with.
	From, Signs, To [32]byte
	// ToID is the [ComputerMark] of the computer. A key is no secret and another computer can name it, but not with the
	// credential of this one.
	ToID string
	Kind string
	Run  string // what the door may ask there; empty for Web
	For  string // the mark of the customer, for the header Iogrid-For
	// Most is in units for AI, in bytes for Web, and 0 where time is charged.
	Most int64
	// Own: the computer is the customer's own. It is free and needs no receipts, and Most does not end it.
	Own             bool
	Issued, Expires time.Time
}

// body has pointers, so that a field that is not there, or is null, is not taken for an empty one.
type body struct {
	Issuer  *string `json:"iss"`
	JTI     *string `json:"jti"`
	Issued  *int64  `json:"iat"`
	Expires *int64  `json:"exp"`
	From    *string `json:"from"`
	Signs   *string `json:"signs"`
	To      *string `json:"to"`
	ToID    *string `json:"to_id"`
	Kind    *string `json:"kind"`
	Run     *string `json:"run"`
	Most    *int64  `json:"most"`
	Own     *bool   `json:"own"`
	For     *string `json:"for"`
}

// fields are the names of a body: all of them, and no other.
var fields = []string{"iss", "jti", "iat", "exp", "from", "signs", "to", "to_id", "kind", "run", "most", "own", "for"}

var (
	idRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	b64  = base64.RawURLEncoding.Strict()
)

// Keys are the public keys that sign passes, by their id. Without any, no pass is taken.
type Keys map[string]ed25519.PublicKey

// ComputerMark is how a pass names a computer: whoever knows its id sees whether it is this one, and whoever reads the
// pass learns nothing about it.
func ComputerMark(jti, computer string) string {
	sum := sha256.Sum256([]byte("iogrid computer 1\x00" + jti + computer))
	return hex.EncodeToString(sum[:16])
}

// KeyID is the thumbprint of a key (RFC 7638), so a new key has a new id by itself.
func KeyID(public ed25519.PublicKey) string {
	sum := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + b64.EncodeToString(public) + `"}`))
	return b64.EncodeToString(sum[:])
}

// Check returns the pass when one of our keys has signed it and it is good now. The error is a Refusal. Two things are
// left for the caller: that the other end has proved From, and, at a computer, that To is its own key.
func (k Keys) Check(text string, now time.Time) (Pass, error) {
	p, err := k.read(text)
	switch {
	case err != nil:
		return Pass{}, err
	case now.Before(p.Issued.Add(-ahead)):
		return Pass{}, Early
	case !now.Before(p.Expires):
		return Pass{}, Old
	}
	return p, nil
}

// read reads the body only when the signature is good.
func (k Keys) read(text string) (Pass, error) {
	parts := strings.Split(text, ".")
	if len(text) > longest || len(parts) != 3 {
		return Pass{}, Form
	}
	head, err := decode(parts[0])
	if err != nil {
		return Pass{}, Form
	}
	kid, before := strings.CutPrefix(string(head), headBefore)
	kid, after := strings.CutSuffix(kid, headAfter)
	signature, err := decode(parts[2])
	if _, ok := key(kid); !ok || !before || !after || err != nil || len(signature) != ed25519.SignatureSize {
		return Pass{}, Form
	}
	public, known := k[kid]
	if !known || len(public) != ed25519.PublicKeySize || !ed25519.Verify(public, []byte(parts[0]+"."+parts[1]), signature) {
		return Pass{}, Signature
	}
	raw, err := decode(parts[1])
	if err != nil {
		return Pass{}, Form
	}
	p, ok := parse(raw)
	if !ok {
		return Pass{}, Form
	}
	return p, nil
}

// decode reads base64url, and there is one way to write each value. The library passes over line ends, also when it is
// strict.
func decode(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, Form
	}
	return b64.DecodeString(s)
}

// key reads 32 bytes.
func key(s string) (k [32]byte, ok bool) {
	raw, err := decode(s)
	if err != nil || len(raw) != len(k) {
		return k, false
	}
	return [32]byte(raw), true
}

// exactly says whether an object has all of our fields, each once and by its exact name, and no other. The library would
// take ORDER for order, and the last one of two.
func exactly(raw []byte) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	read := json.NewDecoder(bytes.NewReader(raw))
	if first, err := read.Token(); err != nil || first != json.Delim('{') {
		return false
	}
	var seen []string
	for read.More() {
		token, err := read.Token()
		name, _ := token.(string)
		var value json.RawMessage
		if err != nil || read.Decode(&value) != nil || !slices.Contains(fields, name) || slices.Contains(seen, name) {
			return false
		}
		seen = append(seen, name)
	}
	return len(seen) == len(fields)
}

func parse(raw []byte) (Pass, bool) {
	var b body
	if !exactly(raw) || json.Unmarshal(raw, &b) != nil {
		return Pass{}, false
	}
	if b.Issuer == nil || b.JTI == nil || b.Issued == nil || b.Expires == nil || b.From == nil || b.Signs == nil || b.To == nil ||
		b.ToID == nil || b.Kind == nil || b.Run == nil || b.Most == nil || b.Own == nil || b.For == nil {
		return Pass{}, false
	}
	from, okFrom := key(*b.From)
	signs, okSigns := key(*b.Signs)
	to, okTo := key(*b.To)
	if !okFrom || !okSigns || !okTo || *b.Issuer != issuer || !idRe.MatchString(*b.JTI) || !idRe.MatchString(*b.ToID) || !idRe.MatchString(*b.For) {
		return Pass{}, false
	}
	// In this order nothing overflows.
	if *b.Issued <= 0 || *b.Expires <= *b.Issued || *b.Expires-*b.Issued > int64(Longest/time.Second) {
		return Pass{}, false
	}
	run := idRe.MatchString(*b.Run)
	switch *b.Kind {
	case AI:
		run = run && *b.Most > 0
	case Program, Build:
		run = run && *b.Most == 0
	case Web:
		run = *b.Run == "" && *b.Most > 0
	default:
		run = false
	}
	if !run {
		return Pass{}, false
	}
	return Pass{
		JTI: *b.JTI, From: from, Signs: signs, To: to, ToID: *b.ToID, Kind: *b.Kind, Run: *b.Run, For: *b.For, Most: *b.Most, Own: *b.Own,
		Issued: time.Unix(*b.Issued, 0).UTC(), Expires: time.Unix(*b.Expires, 0).UTC(),
	}, true
}

// Sign writes a pass. It is for program-gateway alone, and refuses what no reader would take. kid is KeyID of the public
// half of key.
func Sign(p Pass, kid string, key ed25519.PrivateKey) (string, error) {
	if len(key) != ed25519.PrivateKeySize || kid != KeyID(key.Public().(ed25519.PublicKey)) {
		return "", errors.New("direct: this is not the id of the key that signs")
	}
	iss, issued, expires := issuer, p.Issued.Unix(), p.Expires.Unix()
	from, signs, to := b64.EncodeToString(p.From[:]), b64.EncodeToString(p.Signs[:]), b64.EncodeToString(p.To[:])
	raw, err := json.Marshal(body{&iss, &p.JTI, &issued, &expires, &from, &signs, &to, &p.ToID, &p.Kind, &p.Run, &p.Most, &p.Own, &p.For})
	if err != nil {
		return "", err
	}
	if _, ok := parse(raw); !ok {
		return "", errors.New("direct: this is no pass that a reader would take")
	}
	return sign(raw, key), nil
}

func sign(body []byte, key ed25519.PrivateKey) string {
	signed := b64.EncodeToString([]byte(headBefore+KeyID(key.Public().(ed25519.PublicKey))+headAfter)) + "." + b64.EncodeToString(body)
	return signed + "." + b64.EncodeToString(ed25519.Sign(key, []byte(signed)))
}
