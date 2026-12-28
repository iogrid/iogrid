package room

import (
	"bytes"
	"cmp"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The keys of the vectors are made for them and are no secret: 32 times the same byte.
var (
	ourKey    = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32))
	nextKey   = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, 32))
	otherKey  = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{3}, 32))
	roomKey   = bytes.Repeat([]byte{4}, 32)
	otherRoom = bytes.Repeat([]byte{5}, 32)
	orderPair = bytes.Repeat([]byte{6}, 32)
)

const (
	anOrder  = "0123456789abcdef0123456789abcdef"
	aRun     = "00112233445566778899aabbccddeeff"
	another  = "ffeeddccbbaa99887766554433221100"
	begins   = int64(1800000000)
	ends     = begins + 600
	between  = begins + 300
	goodPass = "good"
)

func publicOf(private []byte) []byte {
	key, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		panic(err)
	}
	return key.PublicKey().Bytes()
}

// aBody is the body of a good pass, with these fields changed. nil takes one away.
func aBody(changes map[string]any) []byte {
	b := map[string]any{
		"iss": "iogrid", "jti": "a0a1a2a3a4a5a6a7a8a9aaabacadaeaf", "iat": begins, "exp": ends, "order": anOrder, "run": aRun,
		"level": "sealed", "checked": true, "version": "0.1.10", "room": b64.EncodeToString(publicOf(roomKey)),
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

func withHead(head string, body []byte, signature func(signed []byte) []byte) string {
	signed := b64.EncodeToString([]byte(head)) + "." + b64.EncodeToString(body)
	return signed + "." + b64.EncodeToString(signature([]byte(signed)))
}

func makePasses() []aPass {
	all := needs{Order: anOrder, Run: aRun, Room: b64.EncodeToString(publicOf(roomKey)), Level: Sealed, Checked: true, Version: "0.1.10"}
	good := sign(aBody(nil), ourKey)
	head := headBefore + KeyID(ourKey.Public().(ed25519.PublicKey)) + headAfter
	ours := func(signed []byte) []byte { return ed25519.Sign(ourKey, signed) }
	var out []aPass
	add := func(name string, refused Refusal, now int64, pass string, change func(n *needs)) {
		n := all
		if change != nil {
			change(&n)
		}
		out = append(out, aPass{Name: name, Now: now, Needs: n, Pass: pass, Refused: string(refused)})
	}
	signed := func(name string, refused Refusal, changes map[string]any) {
		add(name, refused, between, sign(aBody(changes), ourKey), nil)
	}

	add(goodPass, "", between, good, nil)
	add("in its last second", "", ends-1, good, nil)
	add("the clock of the door is 60 s behind", "", begins-60, good, nil)
	add("a door that knows only the order", "", between, good, func(n *needs) { *n = needs{Order: anOrder} })
	add("a higher level than needed", "", between, good, func(n *needs) { n.Level = Standard })
	add("a higher version than needed, compared as a number", "", between, good, func(n *needs) { n.Version = "0.1.9" })
	add("checked, and nobody asks for it", "", between, good, func(n *needs) { n.Checked = false })
	add("signed with our next key", "", between, sign(aBody(nil), nextKey), nil)
	signed("with a field that a later version has", "", map[string]any{"later": map[string]any{"a": 1}})
	signed("of the highest level", "", map[string]any{"level": "encrypted-memory"})

	add("old by no second", Old, ends, good, nil)
	add("of yesterday", Old, ends+86400, good, nil)
	add("61 s ahead", Early, begins-61, good, nil)
	add("for another order", OtherOrder, between, good, func(n *needs) { n.Order = another })
	add("a door that does not say its order", OtherOrder, between, good, func(n *needs) { n.Order = "" })
	add("for another run", OtherRun, between, good, func(n *needs) { n.Run = another })
	add("for another key", OtherKey, between, good, func(n *needs) { n.Room = b64.EncodeToString(publicOf(otherRoom)) })
	add("a lower level", LowLevel, between, good, func(n *needs) { n.Level = EncryptedMemory })
	add("a door that needs a level nobody knows", LowLevel, between, good, func(n *needs) { n.Level = "best" })
	add("standard where sealed is needed", LowLevel, between, sign(aBody(map[string]any{"level": "standard"}), ourKey), nil)
	signed("not checked", NotChecked, map[string]any{"checked": false})
	signed("a lower version, compared as a number", LowVersion, map[string]any{"version": "0.1.9"})
	add("a lower first number", LowVersion, between, good, func(n *needs) { n.Version = "1.0.0" })
	add("a door whose version is none", LowVersion, between, good, func(n *needs) { n.Version = "0.1" })

	add("signed by somebody else, who says our key", Signature, between,
		withHead(head, aBody(nil), func(s []byte) []byte { return ed25519.Sign(otherKey, s) }), nil)
	add("signed by somebody else with their own key", Signature, between, sign(aBody(nil), otherKey), nil)
	add("changed after we signed it", Signature, between,
		good[:strings.IndexByte(good, '.')+1]+b64.EncodeToString(aBody(map[string]any{"room": b64.EncodeToString(publicOf(otherRoom))}))+good[strings.LastIndexByte(good, '.'):], nil)
	add("signed by somebody else, and no pass inside", Signature, between, sign([]byte("{}"), otherKey), nil)
	add("a second signature made out of ours", Signature, between, withHead(head, aBody(nil), func(s []byte) []byte { return addOrder(ours(s)) }), nil)

	add("nothing", Form, between, "", nil)
	add("no pass", Form, between, "pass", nil)
	add("without its signature", Form, between, good[:strings.LastIndexByte(good, '.')+1], nil)
	add("a fourth part", Form, between, good+".", nil)
	add("with = at the end", Form, between, good+"==", nil)
	add("its last letter written in another way", Form, between, otherLastLetter(good), nil)
	add("with a line end", Form, between, good+"\n", nil)
	add("a line end in its signature", Form, between, good[:len(good)-4]+"\r\n"+good[len(good)-4:], nil)
	add("a line end in its head", Form, between, good[:4]+"\n"+good[4:], nil)
	add("a mark of the byte order before its head", Form, between, withHead("\ufeff"+head, aBody(nil), ours), nil)
	add("a mark of the byte order before its body", Form, between, withHead(head, append([]byte("\ufeff"), aBody(nil)...), ours), nil)
	add("without an algorithm", Form, between, withHead(strings.Replace(head, "EdDSA", "none", 1), aBody(nil), ours), nil)
	add("our public key as a password", Form, between, withHead(strings.Replace(head, "EdDSA", "HS256", 1), aBody(nil), func(s []byte) []byte {
		mac := hmac.New(sha256.New, ourKey.Public().(ed25519.PublicKey))
		mac.Write(s)
		return mac.Sum(nil)
	}), nil)
	add("another thing that we have signed", Form, between, withHead(strings.Replace(head, "iogrid-pass+jwt", "JWT", 1), aBody(nil), ours), nil)
	add("a head with one field more", Form, between, withHead(strings.Replace(head, `{"alg"`, `{"crit":["x"],"alg"`, 1), aBody(nil), ours), nil)
	add("too long", Form, between, sign(aBody(map[string]any{"later": strings.Repeat("a", 2048)}), ourKey), nil)
	add("no object inside", Form, between, sign([]byte(`"pass"`), ourKey), nil)
	for _, name := range []string{"iss", "jti", "iat", "exp", "order", "run", "level", "checked", "version", "room"} {
		signed("without "+name, Form, map[string]any{name: nil})
	}
	signed("ORDER and no order", Form, map[string]any{"order": nil, "ORDER": anOrder})
	// The K in it is the sign for Kelvin, which some readers of JSON take for a k.
	signed("a field that only looks like checked", NotChecked, map[string]any{"checked": false, "chec\u212aed": true})
	written := func(name, before, after string) {
		body := string(aBody(nil))
		if strings.Count(body, before) != 1 {
			panic(name)
		}
		add(name, Form, between, sign([]byte(strings.Replace(body, before, after, 1)), ourKey), nil)
	}
	order := `"order":"` + anOrder + `"`
	written("two orders, and the last one is right", order, `"order":"`+another+`",`+order)
	written("two orders, and the first one is right", order, order+`,"order":"`+another+`"`)
	written("a time with an exponent", `"iat":1800000000`, `"iat":1.8e9`)
	written("a time with a point", `"iat":1800000000`, `"iat":1800000000.0`)
	written("bytes that are no text", order, order+",\"later\":\"\xff\"")
	signed("of somebody else", Form, map[string]any{"iss": "other"})
	signed("good for 601 s", Form, map[string]any{"exp": begins + 601})
	signed("ends before it begins", Form, map[string]any{"exp": begins - 1})
	signed("a level that nobody knows", Form, map[string]any{"level": "best"})
	signed("checked is a word", Form, map[string]any{"checked": "true"})
	signed("a version with an addition", Form, map[string]any{"version": "0.1.10-trial.2"})
	signed("a version with a zero in front", Form, map[string]any{"version": "0.1.010"})
	signed("a key that is too short", Form, map[string]any{"room": b64.EncodeToString(make([]byte, 31))})
	signed("a run in large letters", Form, map[string]any{"run": strings.ToUpper(aRun)})
	return out
}

// addOrder adds the order of the group to the second half of a signature. The equation still holds, so a
// door that does not look at the size of the number would take it: a second text for one pass.
func addOrder(signature []byte) []byte {
	order, _ := new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	s := slices.Clone(signature[32:])
	slices.Reverse(s)
	sum := new(big.Int).Add(new(big.Int).SetBytes(s), order).FillBytes(make([]byte, 32))
	slices.Reverse(sum)
	return slices.Concat(signature[:32], sum)
}

// otherLastLetter changes bits of the last letter that carry nothing.
func otherLastLetter(pass string) string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	i := strings.IndexByte(letters, pass[len(pass)-1])
	out := pass[:len(pass)-1] + string(letters[i+1])
	a, _ := base64.RawURLEncoding.DecodeString(pass[strings.LastIndexByte(pass, '.')+1:])
	b, _ := base64.RawURLEncoding.DecodeString(out[strings.LastIndexByte(out, '.')+1:])
	if !bytes.Equal(a, b) {
		panic("this is another signature")
	}
	return out
}

func contentOf(length int) []byte {
	out := make([]byte, length)
	for i := range out {
		out[i] = byte(i % 251)
	}
	return out
}

// sealed closes as closeFor does, but the caller says the pieces, their places and the suite.
func sealed(mark, info string, which, public []byte, aead hpke.AEAD, pieces [][]byte, places []byte) string {
	key, err := hpke.DHKEM(ecdh.X25519()).NewPublicKey(public)
	if err != nil {
		panic(err)
	}
	enc, sender, err := hpke.NewSender(key, hpke.HKDFSHA256(), aead, slices.Concat([]byte(info), which))
	if err != nil {
		panic(err)
	}
	out := slices.Concat([]byte(mark), which, enc)
	for i, piece := range pieces {
		c, err := sender.Seal([]byte{places[i]}, piece)
		if err != nil {
			panic(err)
		}
		out = append(out, c...)
	}
	return b64.EncodeToString(out)
}

func makeEnvelopes(t *testing.T, good string) ([]envelope, []changed) {
	keys := NewKeys(ourKey.Public().(ed25519.PublicKey))
	pass, err := keys.Check(good, Needs{Order: anOrder}, time.Unix(between, 0))
	if err != nil {
		t.Fatal(err)
	}
	entry := func(name string, content []byte, closed func(to *bytes.Buffer) error) envelope {
		var to bytes.Buffer
		if err := closed(&to); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		return envelope{Name: name, MadeBy: "go", PrivateKey: b64.EncodeToString(roomKey), Run: aRun, Pass: good, Length: len(content),
			SHA256: hex.EncodeToString(sum[:]), Envelope: b64.EncodeToString(to.Bytes())}
	}
	room := func(name string, content []byte) envelope {
		return entry(name, content, func(to *bytes.Buffer) error { return pass.Close(to, bytes.NewReader(content)) })
	}
	few, two := room("a few words", []byte("only the room reads this")), room("two pieces", contentOf(pieceSize+1))
	order := entry("for an order", []byte("only the room of this order reads this"), func(to *bytes.Buffer) error {
		return CloseForOrder(to, strings.NewReader("only the room of this order reads this"), anOrder, publicOf(orderPair))
	})
	order.PrivateKey, order.Run, order.Pass, order.Order = b64.EncodeToString(orderPair), "", "", anOrder
	handed := `{"order":"` + anOrder + `","key":"` + b64.EncodeToString(orderPair) + `"}`
	key := entry("the key of the order", []byte(handed), func(to *bytes.Buffer) error { return pass.HandOver(to, orderPair) })
	key.Kind = "key"
	envelopes := []envelope{few, room("nothing", nil), two, order, key}

	fewSize, twoSize := len(bytesOf(t, few.Envelope)), len(bytesOf(t, two.Envelope))
	const headSize, first = 72, 72 + pieceSize + 16
	flip := func(name, of string, size, at int) changed {
		return changed{Name: name, Of: of, Take: [][2]int{{0, size}}, Flip: &at}
	}
	sum := sha256.Sum256([]byte(good))
	otherSum := sha256.Sum256([]byte(sign(aBody(map[string]any{"level": "standard"}), ourKey)))
	public, words := publicOf(roomKey), [][]byte{[]byte("only the room reads this")}
	crafted := func(name, of, envelope string) changed { return changed{Name: name, Of: of, Envelope: envelope} }
	return envelopes, []changed{
		flip("another mark", few.Name, fewSize, 7),
		flip("for another pass, says its head", few.Name, fewSize, 8),
		flip("another encapsulated key", few.Name, fewSize, 40),
		flip("one bit of the content", few.Name, fewSize, headSize),
		flip("one bit of the end", few.Name, fewSize, fewSize-1),
		flip("one bit of the second piece", two.Name, twoSize, first),
		{Name: "the last byte is missing", Of: few.Name, Take: [][2]int{{0, fewSize - 1}}},
		{Name: "only a head", Of: few.Name, Take: [][2]int{{0, headSize}}},
		{Name: "half a head", Of: few.Name, Take: [][2]int{{0, 40}}},
		{Name: "no bytes at all", Of: few.Name, Take: [][2]int{}},
		{Name: "one byte more", Of: few.Name, Take: [][2]int{{0, fewSize}, {0, 1}}},
		{Name: "the second piece is missing", Of: two.Name, Take: [][2]int{{0, first}}},
		{Name: "the first piece is missing", Of: two.Name, Take: [][2]int{{0, headSize}, {first, twoSize}}},
		{Name: "the pieces have changed places", Of: two.Name, Take: [][2]int{{0, headSize}, {first, twoSize}, {headSize, first}}},
		{Name: "a piece comes twice", Of: two.Name, Take: [][2]int{{0, first}, {headSize, twoSize}}},
		crafted("closed for another run", few.Name, sealed(markRoom, infoRoom+another, sum[:], public, hpke.AES256GCM(), words, []byte{last})),
		crafted("closed for another pass, with a changed head", few.Name, relabel(t, sealed(markRoom, infoRoom+aRun, otherSum[:], public, hpke.AES256GCM(), words, []byte{last}), sum[:])),
		crafted("closed for another key", few.Name, sealed(markRoom, infoRoom+aRun, sum[:], publicOf(otherRoom), hpke.AES256GCM(), words, []byte{last})),
		crafted("closed with AES-128", few.Name, sealed(markRoom, infoRoom+aRun, sum[:], public, hpke.AES128GCM(), words, []byte{last})),
		crafted("its only piece says that more follows", few.Name, sealed(markRoom, infoRoom+aRun, sum[:], public, hpke.AES256GCM(), words, []byte{more})),
		crafted("a full piece and an empty one", few.Name, sealed(markRoom, infoRoom+aRun, sum[:], public, hpke.AES256GCM(), [][]byte{contentOf(pieceSize), nil}, []byte{more, last})),
		crafted("an encapsulated key of nothing", few.Name, b64.EncodeToString(slices.Concat([]byte(markRoom), sum[:], make([]byte, 32), make([]byte, 40)))),
		crafted("an envelope for the order in place of one for the room", few.Name, order.Envelope),
		crafted("an envelope for the room in place of one for the order", order.Name, few.Envelope),
		crafted("the key of the order in place of content", few.Name, key.Envelope),
		crafted("the key of the order in place of content, with a changed mark", few.Name, remark(t, key.Envelope, markRoom)),
		crafted("content in place of the key of the order", key.Name, room("", []byte(handed)).Envelope),
		crafted("content in place of the key of the order, with a changed mark", key.Name, remark(t, room("", []byte(handed)).Envelope, markKey)),
		crafted("closed for another order", order.Name, sealed(markOrder, infoOrder+another, publicOf(orderPair), publicOf(orderPair), hpke.AES256GCM(), words, []byte{last})),
	}
}

// remark writes another mark in front of an envelope.
func remark(t *testing.T, envelope, mark string) string {
	raw := bytesOf(t, envelope)
	copy(raw, mark)
	return b64.EncodeToString(raw)
}

// relabel writes another pass into the head of an envelope.
func relabel(t *testing.T, envelope string, which []byte) string {
	raw := bytesOf(t, envelope)
	copy(raw[8:40], which)
	return b64.EncodeToString(raw)
}

// TestMakeVectors prints the file anew when ROOM_VECTORS is set. It keeps the envelopes that Rust and
// TypeScript have made. Envelopes have a random part, so they differ each time.
func TestMakeVectors(t *testing.T) {
	if os.Getenv("ROOM_VECTORS") == "" {
		t.Skip("ROOM_VECTORS is not set: the vectors stay as they are")
	}
	v := vectors{
		About: "Read by the tests in Go, Rust and TypeScript: docs/contracts/room-v1.md. The keys were made for this file and are used nowhere else.",
		Keys:  NewKeys(ourKey.Public().(ed25519.PublicKey), nextKey.Public().(ed25519.PublicKey)),
	}
	challenge := bytes.Repeat([]byte{7}, 32)
	bound := sha256.Sum256(slices.Concat([]byte("iogrid proof 1\x00"), challenge, []byte(aRun), publicOf(roomKey)))
	v.Bindings = []binding{{Challenge: b64.EncodeToString(challenge), Run: aRun, Room: b64.EncodeToString(publicOf(roomKey)), SHA256: hex.EncodeToString(bound[:])}}
	v.Passes = makePasses()
	v.Envelopes, v.Changed = makeEnvelopes(t, v.Passes[slices.IndexFunc(v.Passes, func(p aPass) bool { return p.Name == goodPass })].Pass)
	if raw, err := os.ReadFile(vectorsPath); err == nil {
		var before vectors
		if err := json.Unmarshal(raw, &before); err != nil {
			t.Fatal(err)
		}
		for _, e := range before.Envelopes {
			if e.MadeBy != "go" {
				v.Envelopes = append(v.Envelopes, e)
			}
		}
	}
	// The points of small order of Curve25519 with a number below 2^255 (RFC 7748, section 6.1).
	for _, point := range []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
		"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	} {
		raw, err := hex.DecodeString(point)
		if err != nil {
			t.Fatal(err)
		}
		v.CannotClose = append(v.CannotClose, b64.EncodeToString(raw))
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := cmp.Or(enc.Encode(v)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("ROOM_VECTORS"), out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
