package ping

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// says makes the gateway answer the question for its keys with a text.
func says(gateway *pingtest.Ping, status int, text string) {
	gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != wire.EventKeys {
			return false
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
		return true
	})
}

// The example of the Standard Webhooks specification 1.4 for v2a, which nobody here made up: its
// key, its name of the endpoint, its message and its signature.
func TestTheSignatureOfTheSpecificationWithAPublicKey(t *testing.T) {
	const (
		endpoint  = "ep_2fVZdC8Kx9TR4ZoCqHWt3NnLgRb"
		key       = "whpk_uWKK13PfwqyOgrqT0OrWKcS2uVD7e89+oUKnkoPjx7w="
		signature = "v2a,kG9XaxZjAEpKB8KeQQb5G1Xp73YH5Rf5gxoWe7cg1kYMiyspdtZXe9w+dAwKeOurAwxfqmlOG/QR4m9s37DzAg=="
		body      = `{"type":"contact.created","timestamp":"2022-11-03T20:26:10.344522Z","data":{"id":"1f81eb52-5198-4599-803e-771906343485"}}`
		at        = 1674087231
	)
	gateway, s := connected(t)
	fits := func(endpoint, body string) bool {
		t.Helper()
		says(gateway, http.StatusOK, fmt.Sprintf(`{"endpointId":%q,"keys":[%q]}`, endpoint, key))
		k, err := clientOf(s).eventKeys(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		h := http.Header{}
		h.Set("webhook-id", "msg_2KWPBgLlAfxdpx2AI54pPJ85f4W")
		h.Set("webhook-timestamp", fmt.Sprint(at))
		h.Set("webhook-signature", signature)
		m, err := opened(h, []byte(body), time.Unix(at, 0))
		if err != nil {
			t.Fatal(err)
		}
		return k.signed(m)
	}
	if !fits(endpoint, body) {
		t.Error("the example is refused")
	}
	if fits(endpoint+"x", body) || fits(endpoint, body+" ") {
		t.Error("something else than the example is taken")
	}
}

// The signature v2a, with a key that Ping has told us.
func TestOnlyMessagesWithAKeyOfPingCount(t *testing.T) {
	gateway, s := connected(t)
	gateway.Secrets = nil
	first := gateway.Pairs()[0]
	second := pingtest.Pair()
	gateway.SignWith(second, first)
	ours, err := clientOf(s).eventKeys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"type":"payment.paid","payment":{"id":"pay_test_1"}}`)
	now := time.Now()
	good := gateway.Sign(body, now)
	with := func(name, value string) http.Header { h := good.Clone(); h.Set(name, value); return h }
	signature := func(by *pingtest.Ping, pairs ...ed25519.PrivateKey) http.Header {
		by.Secrets = nil
		by.SignWith(pairs...)
		return by.Sign(body, now)
	}
	oneByte := bytes.Clone(body)
	oneByte[len(oneByte)-4]++
	another := pingtest.New() // another merchant of the same gateway, with the same keys and another name
	same := pingtest.New()
	same.Endpoint = gateway.Endpoint
	of := good.Get("webhook-signature")
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.Fields(of)[0], "v2a,"))
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	loose := []byte(strings.Fields(of)[0])
	loose[len(loose)-3]++ // the same 64 bytes, and not the text that base64 has for them
	for name, c := range map[string]struct {
		header http.Header
		body   []byte
		ok     bool
	}{
		"as it was sent":             {good, body, true},
		"with the older key alone":   {signature(same, first), body, true},
		"with the newer key alone":   {signature(same, second), body, true},
		"a stranger's key":           {signature(same, pingtest.Pair()), body, false},
		"another merchant, same key": {signature(another, first, second), body, false},
		"one byte is changed":        {good, oneByte, false},
		"one byte more":              {good, append(bytes.Clone(body), '\n'), false},
		"one bit of the signature":   {with("webhook-signature", "v2a,"+base64.StdEncoding.EncodeToString(raw)), body, false},
		"loose base64":               {with("webhook-signature", string(loose)), body, false},
		"another id":                 {with("webhook-id", "msg_other"), body, false},
		"no id":                      {with("webhook-id", ""), body, false},
		"another time":               {with("webhook-timestamp", fmt.Sprint(now.Unix()+1)), body, false},
		"no time":                    {with("webhook-timestamp", ""), body, false},
		"another version":            {with("webhook-signature", strings.ReplaceAll(of, "v2a,", "v2,")), body, false},
		"another version before it":  {with("webhook-signature", "v3x,AAAA v2a,BBBB v2a v1,CCCC "+of), body, true},
		"too short":                  {with("webhook-signature", of[:40]), body, false},
		"without its version":        {with("webhook-signature", strings.ReplaceAll(of, "v2a,", "")), body, false},
		"five minutes old":           {gateway.Sign(body, now.Add(-5*time.Minute+5*time.Second)), body, true},
		"too old":                    {gateway.Sign(body, now.Add(-5*time.Minute-5*time.Second)), body, false},
		"from the future":            {gateway.Sign(body, now.Add(5*time.Minute+5*time.Second)), body, false},
		"thousands of signatures":    {with("webhook-signature", strings.Repeat("v2a,"+strings.Repeat("A", 86)+"== ", 5000)+of), body, false},
	} {
		m, err := opened(c.header, c.body, now)
		if err != nil && !errors.Is(err, ErrNotFromPing) {
			t.Errorf("%s: %v", name, err)
		}
		if ok := err == nil && ours.signed(m); ok != c.ok {
			t.Errorf("%s: %v, want %v", name, ok, c.ok)
		}
	}
}

// An answer with keys is good, or nothing of it is, and no error says what is in it.
func TestAnAnswerWithKeys(t *testing.T) {
	gateway, s := connected(t)
	key := func(size int) string {
		return "whpk_" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xAB}, size))
	}
	const good = "whpk_uWKK13PfwqyOgrqT0OrWKcS2uVD7e89+oUKnkoPjx7w=" // of the specification
	loose := good[:len(good)-2] + "x="                               // the same 32 bytes, and not the text that base64 has for them
	for name, c := range map[string]struct {
		text string
		ok   bool
	}{
		"one key":                   {`{"endpointId":"a","keys":["` + good + `"]}`, true},
		"more than we know":         {`{"endpointId":"a","keys":["` + good + `","` + good + `"],"news":{}}`, true},
		"no name":                   {`{"keys":["` + good + `"]}`, false},
		"an empty name":             {`{"endpointId":"","keys":["` + good + `"]}`, false},
		"a name that ends anywhere": {`{"endpointId":"a.msg_1","keys":["` + good + `"]}`, false},
		"a name, and then a number": {`{"endpointId":"a","endpointId":1,"keys":["` + good + `"]}`, false},
		"no keys":                   {`{"endpointId":"a"}`, false},
		"an empty list":             {`{"endpointId":"a","keys":[]}`, false},
		"one key is too short":      {`{"endpointId":"a","keys":["` + good + `","` + key(31) + `"]}`, false},
		"a key is too long":         {`{"endpointId":"a","keys":["` + key(33) + `"]}`, false},
		"without whpk_":             {`{"endpointId":"a","keys":["` + good[5:] + `"]}`, false},
		"a secret":                  {`{"endpointId":"a","keys":["whsec_` + good[5:] + `"]}`, false},
		"twice whpk_":               {`{"endpointId":"a","keys":["whpk_` + good + `"]}`, false},
		"a line end in it":          {`{"endpointId":"a","keys":["` + good + `\n"]}`, false},
		"loose base64":              {`{"endpointId":"a","keys":["` + loose + `"]}`, false},
		"a key that is no text":     {`{"endpointId":"a","keys":[1]}`, false},
		"no point of the curve":     {`{"endpointId":"a","keys":["` + good + `","` + keyOf("02") + `"]}`, false},
		"3, and written as p + 3":   {`{"endpointId":"a","keys":["` + keyOf("f0"+strings.Repeat("ff", 30)+"7f") + `"]}`, false},
		"3, as it is written":       {`{"endpointId":"a","keys":["` + keyOf("03") + `"]}`, true},
		"a page":                    {`<html>`, false},
		"nothing":                   {``, false},
	} {
		says(gateway, http.StatusOK, c.text)
		k, err := clientOf(s).eventKeys(t.Context())
		var bad *badKeys
		if (err == nil) != c.ok || (k != nil) != c.ok || err != nil && !errors.As(err, &bad) {
			t.Errorf("%s: %v, %v", name, k, err)
		}
		if err != nil && (strings.Contains(err.Error(), "q6urq6ur") || strings.Contains(err.Error(), "uWKK13")) {
			t.Errorf("%s: the error says what was in the answer: %v", name, err)
		}
	}
	if k, err := func() (*keys, error) { gateway.Instead(nil); return clientOf(s).eventKeys(t.Context()) }(); err != nil || k.endpoint != gateway.Endpoint || len(k.public) != 1 {
		t.Errorf("the answer of the stand-in: %+v, %v", k, err)
	}
}

// keyOf is a public key whose bytes begin with these and end with zeros.
func keyOf(start string) string {
	raw, err := hex.DecodeString(start + strings.Repeat("0", 64-len(start)))
	if err != nil {
		panic(err)
	}
	return "whpk_" + base64.StdEncoding.EncodeToString(raw)
}

// For a point of small order everybody can sign. An answer with one of the eight is a bad one.
func TestAKeyThatEverybodyCanSignFor(t *testing.T) {
	// The points one, two, ... eight times the one with the fifth y of the list, by the sum of the
	// curve: all points whose order divides eight, for there are no more than eight.
	number := func(text string) *big.Int {
		raw, err := hex.DecodeString(text)
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(raw)
		return new(big.Int).SetBytes(raw)
	}
	mul := func(a, b *big.Int) *big.Int { c := new(big.Int).Mul(a, b); return c.Mod(c, curveP) }
	add := func(a, b *big.Int) *big.Int { return new(big.Int).Add(a, b) }
	per := func(a, b *big.Int) *big.Int {
		return mul(a, new(big.Int).ModInverse(new(big.Int).Mod(b, curveP), curveP))
	}
	less := func(a *big.Int) *big.Int { return new(big.Int).Neg(a) }
	y1 := number(anybodys[4])
	yy := mul(y1, y1)
	x1 := new(big.Int).ModSqrt(per(add(yy, less(curve1)), add(mul(curveD, yy), curve1)), curveP)
	if x1 == nil {
		t.Fatal("no point of the curve")
	}
	points := map[string]bool{}
	x, y := x1, y1
	for i := 1; i <= 8; i++ {
		raw := y.FillBytes(make([]byte, 32))
		raw[0] |= byte(x.Bit(0) << 7)
		slices.Reverse(raw)
		points[hex.EncodeToString(raw)] = true
		if neutral := x.Sign() == 0 && y.Cmp(curve1) == 0; neutral != (i == 8) {
			t.Fatalf("%d times the point is %x, %x", i, x, y)
		}
		most := mul(curveD, mul(mul(x, x1), mul(y, y1)))
		x, y = per(add(mul(x, y1), mul(y, x1)), add(curve1, most)), per(add(mul(y, y1), mul(x, x1)), add(curve1, less(most)))
	}
	if len(points) != 8 {
		t.Fatalf("%d points of small order, want 8", len(points))
	}
	// R is the neutral point and S is 0. That fits for the neutral key and each message, and for the
	// others for one message in eight at least: so nobody needs a private key.
	none := append([]byte{1}, make([]byte, ed25519.SignatureSize-1)...)
	gateway, s := connected(t)
	for point := range points {
		raw, _ := hex.DecodeString(point)
		k, fits := &keys{endpoint: "a", public: []ed25519.PublicKey{raw}}, 0
		for i := range 200 {
			if k.signed(&message{id: fmt.Sprint("msg_", i), at: "1674087231", body: greeting, v2a: [][]byte{none}}) {
				fits++
			}
		}
		if fits == 0 {
			t.Errorf("%s: nobody can sign for it", point)
		}
		says(gateway, http.StatusOK, fmt.Sprintf(`{"endpointId":"a","keys":[%q]}`, keyOf(point)))
		var bad *badKeys
		if _, err := clientOf(s).eventKeys(t.Context()); !errors.As(err, &bad) {
			t.Errorf("%s: it is taken as a key of Ping, and %d of 200 messages without any key fit: %v", point, fits, err)
		}
	}
	for i := range 100 { // and no key that somebody has is refused
		if key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{byte(i)}, ed25519.SeedSize)); !ownable(key.Public().(ed25519.PublicKey)) {
			t.Errorf("the key %d is refused", i)
		}
	}
}

// ringed is a shop that knows itself, at a time that the test moves. It has no database, and no
// secret of its messages.
func ringed(t *testing.T) (*pingtest.Ping, *Shop, *time.Time) {
	t.Helper()
	gateway, settings := connected(t)
	gateway.Secrets = nil
	if err := os.Remove(filepath.Join(settings.dir, "events")); err != nil {
		t.Fatal(err)
	}
	s, now := shopOf(settings), time.Now()
	s.caller = newCaller(&anytime{})
	s.now = func() time.Time { return now }
	s.keys.know([]ledger.Shop{{Number: 1, Address: settings.address, Wallet: settings.wallet}}, now)
	return gateway, s, &now
}

// questions counts how often somebody asked for the keys.
func questions(gateway *pingtest.Ping) (n int) {
	for _, call := range gateway.Calls() {
		if call == "GET "+wire.EventKeys {
			n++
		}
	}
	return n
}

// about nothing: such a message needs no database.
var greeting = []byte(`{"type":"hello"}`)

// Keys are read when there are none, and once an hour. An answer that failed forgets nothing, and
// a key that the last good answer does not name is forgotten.
func TestTheKeysAreReadOnceAnHour(t *testing.T) {
	gateway, s, now := ringed(t)
	write(t, s.settings.dir, "events", pingtest.Key())
	by := s.keys.all[0]
	old := gateway.Pairs()[0]
	tell := func() error { return s.Event(t.Context(), gateway.Sign(greeting, *now), greeting) }
	round := func(after time.Duration, want int) {
		t.Helper()
		*now = now.Add(after)
		s.keep(t.Context(), by)
		if n := questions(gateway); n != want {
			t.Errorf("%d questions so far, want %d", n, want)
		}
	}
	round(0, 1)
	round(time.Minute, 1)
	round(57*time.Minute, 1)
	round(time.Minute, 2)
	if err := tell(); err != nil {
		t.Errorf("a good message: %v", err)
	}

	says(gateway, http.StatusBadGateway, "")
	round(59*time.Minute, 3)
	round(time.Minute, 4) // the next round tries again
	round(100*time.Hour, 5)
	if err := tell(); err != nil {
		t.Errorf("a failed answer took the keys away: %v", err)
	}

	gateway.Instead(nil)
	fresh := pingtest.Pair()
	gateway.SignWith(fresh, old)
	round(time.Minute, 6)
	gateway.SignWith(old)
	if err := tell(); err != nil {
		t.Errorf("the older of two keys: %v", err)
	}
	gateway.SignWith(fresh)
	round(59*time.Minute, 7)
	gateway.SignWith(old)
	if err := tell(); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("a key that Ping does not name any more: %v", err)
	}
}

// The key changes between two messages. The first one after that is refused where we asked less
// than a minute ago, and is good when it comes again. No question follows within a minute.
func TestTheKeyChangesBetweenTwoMessages(t *testing.T) {
	gateway, s, now := ringed(t)
	tell := func(by *pingtest.Ping) error { return s.Event(t.Context(), by.Sign(greeting, *now), greeting) }
	s.keep(t.Context(), s.keys.all[0])
	if err := tell(gateway); err != nil {
		t.Fatal(err)
	}
	gateway.SignWith(pingtest.Pair())
	*now = now.Add(59 * time.Second)
	if err := tell(gateway); !errors.Is(err, ErrNotFromPing) || questions(gateway) != 1 {
		t.Errorf("with the new key, within a minute: %v after %d questions", err, questions(gateway))
	}
	*now = now.Add(time.Second)
	if err := tell(gateway); err != nil || questions(gateway) != 2 {
		t.Errorf("a minute later: %v after %d questions", err, questions(gateway))
	}
	*now = now.Add(59 * time.Second)
	if err := tell(pingtest.New()); !errors.Is(err, ErrNotFromPing) || questions(gateway) != 2 {
		t.Errorf("a stranger: %v after %d questions", err, questions(gateway))
	}
	if err := tell(gateway); err != nil {
		t.Errorf("a good one after him: %v", err)
	}
}

// Everybody can send us messages. However many are wrong, Ping is asked once a minute at most,
// also while it does not answer, and also when whoever sent one hangs up at once.
func TestAFloodOfWrongMessages(t *testing.T) {
	for name, status := range map[string]int{"Ping answers": 0, "Ping is away": http.StatusBadGateway} {
		t.Run(name, func(t *testing.T) {
			gateway, s, now := ringed(t)
			if status != 0 {
				says(gateway, status, "")
			}
			stranger := pingtest.New()
			start, last, before := *now, time.Time{}, 0
			for range 600 {
				ctx, hangUp := context.WithCancel(t.Context())
				if now.Unix()%2 == 0 {
					hangUp()
				}
				if err := s.Event(ctx, stranger.Sign(greeting, *now), greeting); err == nil {
					t.Fatal("a stranger's message was taken")
				}
				hangUp()
				if n := questions(gateway); n != before {
					if n != before+1 || !last.IsZero() && now.Sub(last) < time.Minute {
						t.Fatalf("%d questions after %s, the last one at %s", n, now.Sub(start), last.Sub(start))
					}
					before, last = n, *now
				}
				*now = now.Add(time.Second)
			}
			if before != 10 {
				t.Errorf("%d questions in ten minutes, want 10", before)
			}
		})
	}
}

// Many wrong messages at the same moment are one question, and nobody waits for its answer.
func TestManyWrongMessagesAtOnce(t *testing.T) {
	gateway, s, now := ringed(t)
	asked, answer := make(chan struct{}, 100), make(chan struct{})
	gateway.Instead(func(http.ResponseWriter, *http.Request) bool { asked <- struct{}{}; <-answer; return false })
	first := make(chan error)
	go func() { first <- s.Event(t.Context(), gateway.Sign(greeting, *now), greeting) }()
	<-asked
	for range 50 {
		if err := s.Event(t.Context(), pingtest.New().Sign(greeting, *now), greeting); !errors.Is(err, errAsking) {
			t.Fatalf("while somebody asks: %v", err)
		}
	}
	close(answer)
	if err := <-first; err != nil {
		t.Errorf("the message that made us ask: %v", err)
	}
	if n := questions(gateway); n != 1 {
		t.Errorf("%d questions, want 1", n)
	}
}

// With the signature v1 alone nothing is asked, and it goes on as it was before there were keys.
func TestTheSecretAlone(t *testing.T) {
	gateway, s, now := ringed(t)
	secret := pingtest.Key()
	write(t, s.settings.dir, "events", secret)
	gateway.Secrets = []string{secret}
	gateway.SignWith()
	if !s.connected() || s.broken() || len(s.missing()) != 0 || !s.Payable(ledger.TopUp{Shop: s.here()}) {
		t.Errorf("the secret is not enough: %q", s.missing())
	}
	if err := s.Event(t.Context(), gateway.Sign(greeting, *now), greeting); err != nil {
		t.Fatalf("a good message: %v", err)
	}
	stranger := pingtest.New()
	stranger.SignWith()
	if err := s.Event(t.Context(), stranger.Sign(greeting, *now), greeting); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("another secret: %v", err)
	}
	if n := s.refused.Load(); n != 1 {
		t.Errorf("%d messages were counted as refused", n)
	}
	// One good signature of either kind is enough, whatever the other one is.
	wrong := pingtest.New()
	wrong.Secrets, gateway.Secrets = gateway.Secrets, nil
	if err := s.Event(t.Context(), wrong.Sign(greeting, *now), greeting); err != nil {
		t.Errorf("a good v1 beside a v2a that fits nothing: %v", err)
	}
	if n := len(gateway.Calls()); n != 0 {
		t.Errorf("%d calls to Ping", n)
	}
	if err := s.Event(t.Context(), gateway.Sign(greeting, *now), greeting); !errors.Is(err, ErrNotFromPing) { // it signs with nothing now
		t.Errorf("a message without any signature: %v", err)
	}
}

// The only signature is one with our secret, and we have no secret: nobody can have made it.
func TestASecretThatNobodyHas(t *testing.T) {
	gateway, s, now := ringed(t)
	s.keep(t.Context(), s.keys.all[0])
	stranger := pingtest.New()
	stranger.SignWith()
	if err := s.Event(t.Context(), stranger.Sign(greeting, *now), greeting); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("a message that only has v1: %v", err)
	}
	if err := s.Event(t.Context(), gateway.Sign(greeting, *now), greeting); err != nil {
		t.Errorf("a good one: %v", err)
	}
}

// Our file with the secret is there and wrong. The keys do without it, and who can check nothing
// else says that he cannot tell, so that the message comes again.
func TestAWrongFileBesideTheKeys(t *testing.T) {
	gateway, s, now := ringed(t)
	write(t, s.settings.dir, "events", "nonsense")
	only := pingtest.New()
	only.SignWith()
	if err := s.Event(t.Context(), only.Sign(greeting, *now), greeting); err == nil || errors.Is(err, ErrNotFromPing) {
		t.Errorf("only v1, and our file is wrong: %v", err)
	}
	says(gateway, http.StatusBadGateway, "")
	if err := s.Event(t.Context(), gateway.Sign(greeting, *now), greeting); err == nil || errors.Is(err, ErrNotFromPing) || s.connected() {
		t.Errorf("no way to check it: %v", err)
	}
	gateway.Instead(nil)
	*now = now.Add(time.Minute)
	if err := s.Event(t.Context(), gateway.Sign(greeting, *now), greeting); err != nil {
		t.Errorf("a good message: %v", err)
	}
	if missing := s.missing(); !s.connected() || s.broken() || len(missing) != 1 || !strings.Contains(missing[0], "events") {
		t.Errorf("connected %v, and wrong is %q", s.connected(), missing)
	}
}
