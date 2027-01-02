package direct

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// The keys of the vectors are made for them and are no secret: 32 times the same byte.
var (
	ourSeed  = bytes.Repeat([]byte{1}, 32)
	nextSeed = bytes.Repeat([]byte{2}, 32)
	doorSeed = bytes.Repeat([]byte{3}, 32)
	ourKey   = ed25519.NewKeyFromSeed(ourSeed)
	nextKey  = ed25519.NewKeyFromSeed(nextSeed)
	doorKey  = ed25519.NewKeyFromSeed(doorSeed)
	otherKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{4}, 32))
)

const (
	aPassID = "a0a1a2a3a4a5a6a7a8a9aaabacadaeaf"
	aRun    = "00112233445566778899aabbccddeeff"
	aMark   = "0123456789abcdef0123456789abcdef"
	aPC     = "00000000-0000-4000-8000-000000000001"
	begins  = int64(1800000000)
	ends    = begins + 600
	between = begins + 300
)

func publicOf(private ed25519.PrivateKey) (k [32]byte) {
	copy(k[:], private.Public().(ed25519.PublicKey))
	return k
}

func anyKey(b byte) [32]byte { return [32]byte(bytes.Repeat([]byte{b}, 32)) }

func aGoodPass() Pass {
	return Pass{JTI: aPassID, From: anyKey(0x11), Signs: publicOf(doorKey), To: anyKey(0x22), ToID: ComputerMark(aPassID, aPC), Kind: AI, Run: aRun, For: aMark, Most: 1000,
		Issued: time.Unix(begins, 0).UTC(), Expires: time.Unix(ends, 0).UTC()}
}

// bodyOf is the body of a pass, with these fields changed. nil takes one away.
func bodyOf(p Pass, changes map[string]any) []byte {
	b := map[string]any{
		"iss": "iogrid", "jti": p.JTI, "iat": p.Issued.Unix(), "exp": p.Expires.Unix(), "from": b64.EncodeToString(p.From[:]),
		"signs": b64.EncodeToString(p.Signs[:]), "to": b64.EncodeToString(p.To[:]), "to_id": p.ToID, "kind": p.Kind, "run": p.Run,
		"most": p.Most, "own": p.Own, "for": p.For,
	}
	for name, value := range changes {
		if b[name] = value; value == nil {
			delete(b, name)
		}
	}
	raw, err := json.Marshal(b)
	if err != nil {
		panic(err)
	}
	return raw
}

func withHead(head string, body []byte, key ed25519.PrivateKey) string {
	signed := b64.EncodeToString([]byte(head)) + "." + b64.EncodeToString(body)
	return signed + "." + b64.EncodeToString(ed25519.Sign(key, []byte(signed)))
}

func changed(changes map[string]any) string { return sign(bodyOf(aGoodPass(), changes), ourKey) }

func makePasses() []aPass {
	var out []aPass
	good := func(name string, now int64, key ed25519.PrivateKey, p Pass) string {
		text, err := Sign(p, KeyID(key.Public().(ed25519.PublicKey)), key)
		if err != nil {
			panic(err)
		}
		out = append(out, aPass{Name: name, Now: now, Pass: text, Says: bodyOf(p, nil)})
		return text
	}
	bad := func(name string, why Refusal, now int64, text string) {
		out = append(out, aPass{Name: name, Now: now, Pass: text, Refused: string(why)})
	}

	plain := good("for a model", between, ourKey, aGoodPass())
	own := aGoodPass()
	own.Own = true
	good("at the customer's own computer, by a clock that is 60 s behind", begins-60, ourKey, own)
	build := aGoodPass()
	build.Kind, build.Most = Build, 0
	good("for a build, signed with our next key, in its last second", ends-1, nextKey, build)

	body := string(bodyOf(aGoodPass(), nil))
	ourHead := headBefore + KeyID(ourKey.Public().(ed25519.PublicKey)) + headAfter
	bad("with a field that we do not know", Form, between, changed(map[string]any{"later": 1}))
	bad("with a field twice, and both say the same", Form, between, sign([]byte(strings.Replace(body, `"own":false`, `"own":false,"own":false`, 1)), ourKey))
	bad("without the field that says whose computer it is", Form, between, changed(map[string]any{"own": nil}))
	bad("a pass of another kind that the same key could sign", Form, between, withHead(strings.Replace(ourHead, "direct", "pass", 1), bodyOf(aGoodPass(), nil), ourKey))
	bad("a run where there is none: in the whole web", Form, between, changed(map[string]any{"kind": "web"}))
	bad("nothing may be used with it", Form, between, changed(map[string]any{"most": 0}))
	bad("good for 601 s", Form, between, changed(map[string]any{"exp": begins + 601}))
	bad("too long, with nothing but spaces", Form, between, sign([]byte(body+strings.Repeat(" ", 1600)), ourKey))
	bad("signed by somebody else, who says our key", Signature, between, withHead(ourHead, bodyOf(aGoodPass(), nil), otherKey))
	bad("with more than we have signed for", Signature, between,
		plain[:strings.IndexByte(plain, '.')+1]+b64.EncodeToString(bodyOf(aGoodPass(), map[string]any{"most": 1001}))+plain[strings.LastIndexByte(plain, '.'):])
	bad("by a clock that is 61 s behind", Early, begins-61, plain)
	bad("over, in the very second", Old, ends, plain)
	return out
}

func makeReceipts() []aReceipt {
	signs := b64.EncodeToString(doorKey.Public().(ed25519.PublicKey))
	plain := Receipt(aPassID, 41, doorKey)
	return []aReceipt{
		{Name: "for 41 units", Receipt: plain, Signs: signs, JTI: aPassID, Amount: 41},
		{Name: "for 50 GB, more than 32 bits", Receipt: Receipt(aPassID, 50_000_000_000, doorKey), Signs: signs, JTI: aPassID, Amount: 50_000_000_000},
		{Name: "signed by another door", Receipt: Receipt(aPassID, 41, otherKey), Signs: signs, Refused: string(Signature)},
		{Name: "another amount than the one that was signed", Receipt: strings.Replace(plain, ".41.", ".410.", 1), Signs: signs, Refused: string(Signature)},
		{Name: "the amount with a zero before it", Receipt: strings.Replace(plain, ".41.", ".041.", 1), Signs: signs, Refused: string(Form)},
		{Name: "of a second version", Receipt: "2" + plain[1:], Signs: signs, Refused: string(Form)},
	}
}

func makeUnits() []someUnits {
	n := func(n int) *int { return &n }
	return []someUnits{
		{Kind: "chat", In: n(0), Out: n(0), Units: 1},
		{Kind: "chat", In: n(1), Out: n(1), Units: 3},
		{Kind: "chat", In: n(1000), Out: n(1000), Units: 3},
		{Kind: "chat", In: n(1001), Out: n(1000), Units: 4},
		{Kind: "chat", In: n(16384), Out: n(8192), Units: 35},
		{Kind: "transcription", Milliseconds: n(0), Units: 1},
		{Kind: "transcription", Milliseconds: n(1), Units: 5},
		{Kind: "transcription", Milliseconds: n(60_000), Units: 5},
		{Kind: "transcription", Milliseconds: n(60_001), Units: 10},
		{Kind: "speech", Characters: n(1), Units: 10},
		{Kind: "speech", Characters: n(1000), Units: 10},
		{Kind: "speech", Characters: n(1001), Units: 20},
	}
}

// TestMakeVectors writes the file anew when DIRECT_VECTORS names it, "-" for the log of the test.
func TestMakeVectors(t *testing.T) {
	to := os.Getenv("DIRECT_VECTORS")
	if to == "" {
		t.Skip("DIRECT_VECTORS is not set: the vectors stay as they are")
	}
	v := vectors{
		About:    "Read by the tests in Go and Rust: docs/contracts/direct-v1.md. The keys were made for this file and are used nowhere else.",
		Keys:     Keys{},
		Seeds:    map[string]string{"ours": b64.EncodeToString(ourSeed), "ours_next": b64.EncodeToString(nextSeed), "the_door_signs_receipts_with": b64.EncodeToString(doorSeed)},
		Passes:   makePasses(),
		Receipts: makeReceipts(),
		Units:    makeUnits(),
	}
	for _, key := range []ed25519.PrivateKey{ourKey, nextKey} {
		public := key.Public().(ed25519.PublicKey)
		v.Keys[KeyID(public)] = public
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	if to == "-" {
		t.Log("\n" + out.String())
		return
	}
	if err := os.WriteFile(to, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
