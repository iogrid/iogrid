package direct

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

// vectors is docs/contracts/direct-v1/vectors.json. The tests in Rust read the same file.
type vectors struct {
	About string `json:"about"`
	Keys  Keys   `json:"keys"`
	// Seeds are the private halves, for a test that signs something itself.
	Seeds    map[string]string `json:"seeds"`
	Passes   []aPass           `json:"passes"`
	Receipts []aReceipt        `json:"receipts"`
	Units    []someUnits       `json:"units"`
}

type aPass struct {
	Name string `json:"name"`
	Now  int64  `json:"now"`
	Pass string `json:"pass"`
	// Says is the body of a good one, Refused the word of a bad one.
	Says    json.RawMessage `json:"says,omitempty"`
	Refused string          `json:"refused,omitempty"`
}

type aReceipt struct {
	Name    string `json:"name"`
	Receipt string `json:"receipt"`
	Signs   string `json:"signs"`
	JTI     string `json:"jti,omitempty"`
	Amount  int64  `json:"amount,omitempty"`
	Refused string `json:"refused,omitempty"`
}

type someUnits struct {
	Kind         string `json:"kind"`
	In           *int   `json:"in,omitempty"`
	Out          *int   `json:"out,omitempty"`
	Milliseconds *int   `json:"milliseconds,omitempty"`
	Characters   *int   `json:"characters,omitempty"`
	Units        int    `json:"units"`
}

func readVectors(t *testing.T) (v vectors) {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/contracts/direct-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Passes) != 15 || len(v.Receipts) != 6 || len(v.Units) != 12 {
		t.Fatalf("%d passes, %d receipts, %d units", len(v.Passes), len(v.Receipts), len(v.Units))
	}
	return v
}

func TestVectors(t *testing.T) {
	v := readVectors(t)
	for _, c := range v.Passes {
		p, err := v.Keys.Check(c.Pass, time.Unix(c.Now, 0))
		if c.Refused != "" {
			if !errors.Is(err, Refusal(c.Refused)) || p != (Pass{}) {
				t.Errorf("%s: %v %+v, want %s", c.Name, err, p, c.Refused)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		var got, want any
		if json.Unmarshal(bodyOf(p, nil), &got) != nil || json.Unmarshal(c.Says, &want) != nil {
			t.Fatal(c.Name)
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if !bytes.Equal(a, b) {
			t.Errorf("%s: says %s, want %s", c.Name, a, b)
		}
	}
	for _, c := range v.Receipts {
		signs, ok := key(c.Signs)
		if !ok {
			t.Fatal(c.Name)
		}
		jti, amount, err := ReadReceipt(c.Receipt, signs)
		if c.Refused != "" {
			if !errors.Is(err, Refusal(c.Refused)) || jti != "" || amount != 0 {
				t.Errorf("%s: %q %d %v, want %s", c.Name, jti, amount, err, c.Refused)
			}
		} else if err != nil || jti != c.JTI || amount != c.Amount || Receipt(jti, amount, doorKey) != c.Receipt {
			t.Errorf("%s: %q %d %v", c.Name, jti, amount, err)
		}
	}
	for _, c := range v.Units {
		got := -1
		switch c.Kind {
		case "chat":
			got = ChatUnits(*c.In, *c.Out)
		case "transcription":
			got = TranscriptUnits(time.Duration(*c.Milliseconds) * time.Millisecond)
		case "speech":
			got = SpeechUnits(*c.Characters)
		}
		if got != c.Units {
			t.Errorf("%+v: %d units", c, got)
		}
	}
}

// What the vectors have no room for.
func TestPass_OneFormOnly(t *testing.T) {
	keys := readVectors(t).Keys
	now := time.Unix(between, 0)
	good := changed(nil)
	body := string(bodyOf(aGoodPass(), nil))
	written := func(before, after string) string {
		if strings.Count(body, before) != 1 {
			t.Fatalf("%q is not there once", before)
		}
		return sign([]byte(strings.Replace(body, before, after, 1)), ourKey)
	}
	cases := map[string]string{
		"nothing": "", "no pass": "a.b.c", "a fourth part": good + ".", "= at the end": good + "==", "a line end": good + "\n",
		"a line end inside": good[:9] + "\r\n" + good[9:], "no object": sign([]byte(`"pass"`), ourKey), "two objects": sign([]byte(body+"{}"), ourKey),
		"bytes that are no text": written(`"own":false`, `"own":false,"later":"`+"\xff"+`"`),
		"RUN in place of run":    written(`"run"`, `"RUN"`), "a time with a point": written(`"iat":1800000000`, `"iat":1800000000.0`),
		"a time with an exponent": written(`"iat":1800000000`, `"iat":18e8`), "null for a field": written(`"own":false`, `"own":null`),
		"null for the amount": written(`"most":1000`, `"most":null`), "ends before it begins": changed(map[string]any{"exp": begins - 1}),
		"ends so late that the difference has no room": changed(map[string]any{"iat": int64(math.MinInt64), "exp": int64(math.MaxInt64)}),
		"of somebody else": changed(map[string]any{"iss": "other"}), "a kind that nobody knows": changed(map[string]any{"kind": "phone"}),
		"a build with an amount": changed(map[string]any{"kind": "build"}), "less than nothing": changed(map[string]any{"most": -1}),
		"a run in large letters": changed(map[string]any{"run": strings.ToUpper(aRun)}), "no run": changed(map[string]any{"run": ""}),
		"no mark": changed(map[string]any{"for": ""}), "a key of 31 bytes": changed(map[string]any{"to": b64.EncodeToString(make([]byte, 31))}),
	}
	for _, name := range fields {
		cases["without "+name] = changed(map[string]any{name: nil})
	}
	for name, text := range cases {
		if p, err := keys.Check(text, now); !errors.Is(err, Form) {
			t.Errorf("%s: %v %+v", name, err, p)
		}
	}
	web := aGoodPass()
	web.Kind, web.Run, web.Most = Web, "", 5<<30
	text, err := Sign(web, KeyID(ourKey.Public().(ed25519.PublicKey)), ourKey)
	if p, no := keys.Check(text, now); err != nil || no != nil || p != web {
		t.Errorf("the whole web: %v %v %+v", err, no, p)
	}
	if _, err := keys.Check(sign(bodyOf(aGoodPass(), nil), otherKey), now); !errors.Is(err, Signature) {
		t.Errorf("a key that nobody knows: %v", err)
	}
	if _, err := (Keys)(nil).Check(good, now); !errors.Is(err, Signature) {
		t.Errorf("no keys at all: %v", err)
	}
}

func TestSign_RefusesWhatNobodyTakes(t *testing.T) {
	kid := KeyID(ourKey.Public().(ed25519.PublicKey))
	for name, change := range map[string]func(p *Pass){
		"no amount": func(p *Pass) { p.Most = 0 }, "11 minutes": func(p *Pass) { p.Expires = p.Issued.Add(11 * time.Minute) },
		"no run": func(p *Pass) { p.Run = "" }, "no number": func(p *Pass) { p.JTI = "" }, "no mark": func(p *Pass) { p.For = "" },
	} {
		p := aGoodPass()
		change(&p)
		if text, err := Sign(p, kid, ourKey); err == nil || text != "" {
			t.Errorf("%s: signed", name)
		}
	}
	if text, err := Sign(aGoodPass(), kid, nextKey); err == nil || text != "" {
		t.Error("signed with a key under the name of another one")
	}
	if Receipt("x", 1, doorKey) != "" || Receipt(aPassID, -1, doorKey) != "" || Receipt(aPassID, 1, nil) != "" {
		t.Error("a receipt for nothing")
	}
}

func TestReceipt_OfAnotherPass(t *testing.T) {
	r := Receipt(aPassID, 7, doorKey)
	if jti, err := ReceiptOf(r); err != nil || jti != aPassID {
		t.Fatal(jti, err)
	}
	moved := strings.Replace(r, aPassID, aRun, 1)
	if _, _, err := ReadReceipt(moved, publicOf(doorKey)); !errors.Is(err, Signature) {
		t.Errorf("a receipt moved to another pass: %v", err)
	}
	for _, bad := range []string{"", "1..1.x", r + ".", r + "\n", strings.Replace(r, ".7.", ".+7.", 1), strings.Replace(r, ".7.", ".-7.", 1),
		strings.Replace(r, ".7.", ".9223372036854775808.", 1), strings.Replace(r, ".7.", ".00.", 1)} {
		if _, err := ReceiptOf(bad); !errors.Is(err, Form) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestKeys_ReadAgain(t *testing.T) {
	had := readVectors(t).Keys
	raw, err := json.Marshal(had)
	if err != nil {
		t.Fatal(err)
	}
	var again Keys
	if err := json.Unmarshal(raw, &again); err != nil || len(again) != 2 {
		t.Fatal(err, again)
	}
	for _, bad := range []string{`{"keys":[]}`, `{}`, strings.ReplaceAll(string(raw), `"kid":"`, `"kid":"x`), strings.ReplaceAll(string(raw), `"sig"`, `"enc"`)} {
		if err := json.Unmarshal([]byte(bad), &again); err == nil || len(again) != 2 {
			t.Errorf("%s: %v, %d keys left", bad, err, len(again))
		}
	}
}
