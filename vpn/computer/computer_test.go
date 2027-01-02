package computer

import (
	"bytes"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"

	"golang.org/x/crypto/blake2s"
)

func message(kind byte, length int) []byte {
	m := make([]byte, length)
	for i := range m {
		m[i] = byte(i*7 + 3)
	}
	copy(m, []byte{kind, 0, 0, 0})
	return m
}

func TestDisguise(t *testing.T) {
	d := disguiseFor(bytes.Repeat([]byte{9}, 32))
	for _, m := range [][]byte{message(1, 148), message(2, 92), message(3, 64), message(4, 32), message(4, 1137), message(4, 1138), message(4, 1452)} {
		for range 200 {
			p := d.close(nil, m)
			if isPlain(p) || len(p) > filled && len(p) > len(m) {
				t.Fatalf("kind %d of %d bytes: %d bytes, plain %v", m[0], len(m), len(p), isPlain(p))
			}
			if n := d.open(p); !bytes.Equal(p[:n], m) {
				t.Fatalf("kind %d of %d bytes comes out with %d", m[0], len(m), n)
			}
		}
	}
	for length := range 300 {
		p := make([]byte, length)
		_, _ = rand.Read(p)
		if n := d.open(p); n > length {
			t.Fatal(n, "of", length)
		}
	}
	if d.open(disguiseFor(bytes.Repeat([]byte{8}, 32)).close(nil, message(1, 148))) != 0 {
		t.Error("the disguise for another computer opens")
	}
}

// The same bytes stand in the tests of the exit (daemon/crates/routing/src/disguise.rs) and of the iPhone.
func TestTheExitMakesTheSameDisguise(t *testing.T) {
	exit, fill := make([]byte, 32), make([]byte, 20)
	for i := range exit {
		exit[i] = byte(i)
	}
	for i := range fill {
		fill[i] = byte(100 + i)
	}
	d := disguiseFor(exit)
	for _, is := range []struct {
		message, fill []byte
		want          string
	}{{message(1, 148), fill, "b9c03b13a248f516"}, {message(4, 32), fill[:5], "a5268b6553963de6"}, {message(4, 1400), nil, "5139431a84b7c5b3"}} {
		sum := blake2s.Sum256(d.closeWith(nil, is.message, is.fill))
		if got := hex.EncodeToString(sum[:8]); got != is.want {
			t.Errorf("kind %d: %s, not %s", is.message[0], got, is.want)
		}
	}
}

// What another library has closed for the iPhone (mobile/iphone/tests/main.swift) opens here too.
func TestSecondKey(t *testing.T) {
	swift, err := os.ReadFile("../../mobile/iphone/tests/main.swift")
	if err != nil {
		t.Fatal(err)
	}
	sealed := string(regexp.MustCompile(`let sealed = "([^"]+)"`).FindSubmatch(swift)[1])
	seed := make([]byte, 64)
	for i := range seed {
		seed[i] = byte(i)
	}
	key, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		t.Fatal(err)
	}
	s, theirs, mine := secondKey{key}, bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	const want = "o6mF3MRxaptFd25agSrkuRc+asX9wlaFMbKjAGPcSL4="
	if got, err := s.mix(sealed, theirs, mine); err != nil || base64.StdEncoding.EncodeToString(got) != want {
		t.Error("another key", err)
	}
	if got, _ := s.mix(sealed, mine, theirs); base64.StdEncoding.EncodeToString(got) == want {
		t.Error("other ends have the same key")
	}
	if _, err := s.mix("bm90aGluZw==", theirs, mine); err == nil {
		t.Error("what is no answer gives a key")
	}
}

func TestWho(t *testing.T) {
	if got := number([8]byte{7: 7}); got != "0000000000000007" {
		t.Error(got)
	}
	// The same pair as in billing-svc, TestRegisterConsumerAccount_DeterministicWorkspace.
	if got := (who{Number: "1234567890123456"}).customer(); got != "0da7d6fc-a82e-588b-98a0-fcc73b46fcfb" {
		t.Error(got)
	}
	file := filepath.Join(t.TempDir(), "sub", "state.json")
	first, err := remember(file)
	if err != nil {
		t.Fatal(err)
	}
	if is, err := os.Stat(file); err != nil || is.Mode().Perm() != 0o600 && runtime.GOOS != "windows" { // there its folder has the rights
		t.Error("others can read it", err)
	}
	if again, err := remember(file); err != nil || again.Number != first.Number || !bytes.Equal(again.Key, first.Key) {
		t.Error("it is another computer now", err)
	}
	if err := os.WriteFile(file, []byte(`{"number":"12`), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, err := remember(file); err != nil || again.Number == first.Number || len(again.Number) != 16 || again.public() == nil {
		t.Error("half a file", err)
	} else if kept, err := os.ReadFile(again.aside); err != nil || string(kept) != `{"number":"12` {
		t.Error("the file with the number is gone", err)
	}
}

// Taken away while it is on, and installed again: the same number, and off.
func TestWhatStays(t *testing.T) {
	folder := t.TempDir()
	if err := rest(folder); err != nil {
		t.Error("there was none yet", err)
	}
	first, err := remember(memoryOf(folder))
	if err != nil {
		t.Fatal(err)
	}
	first.On, first.Place, first.For, first.Month, first.Before = true, "de-frankfurt", "501", codeOne, []string{codeTwo}
	// One that could not be read, from an earlier time.
	aside := memoryOf(folder) + ".20270101T000000"
	if err := errors.Join(first.save(), os.WriteFile(aside, []byte(codeOne), 0o600), rest(folder)); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(memoryOf(folder)); err != nil || string(b) != `{"number":"`+first.Number+`"}` {
		t.Errorf("more than the number stays: %s %v", b, err)
	}
	if all, err := os.ReadDir(folder); err != nil || len(all) != 1 {
		t.Error(all, err)
	}
	again, err := remember(memoryOf(folder))
	if err != nil || again.Number != first.Number || again.On || again.public() == nil || bytes.Equal(again.Key, first.Key) {
		t.Error("it is another computer now, or on, or has its old key", err)
	}
	if once, err := remember(memoryOf(folder)); err != nil || !bytes.Equal(once.Key, again.Key) {
		t.Error("the new key is not kept", err)
	}
}

// The same as in the tests of the iPhone app.
func TestPulse(t *testing.T) {
	begun := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for name, is := range map[string]struct {
		each counters
		lost int // at which look; 0: never
	}{
		"a computer that says nothing":      {counters{}, 0},
		"answers come":                      {counters{received: 1000, sent: 500}, 0},
		"only empty words go":               {counters{sent: 32}, 0},
		"questions without an answer":       {counters{sent: 200}, 5},
		"it only begins anew, and is deaf":  {counters{received: 148, sent: 200}, 5},
		"empty words come as answers, too":  {counters{received: 32, sent: 200}, 0},
		"the other end has nothing to send": {counters{received: 32}, 0},
	} {
		var p pulse
		var c counters
		lost := 0
		p.isLost(c, begun)
		for look := 1; look <= 12 && lost == 0; look++ {
			c.received += is.each.received
			c.sent += is.each.sent
			if p.isLost(c, begun.Add(time.Duration(look)*5*time.Second)) {
				lost = look
			}
		}
		if lost != is.lost {
			t.Errorf("%s: lost at look %d, not %d", name, lost, is.lost)
		}
	}
	// After a sleep it counts anew.
	var p pulse
	p.isLost(counters{}, begun)
	p.isLost(counters{sent: 200}, begun.Add(5*time.Second))
	if p.isLost(counters{sent: 400}, begun.Add(4000*time.Second)) || p.isLost(counters{sent: 600}, begun.Add(4005*time.Second)) {
		t.Error("lost after a sleep")
	}
	// Who looks for another computer may take that long too, and nobody has answered meanwhile.
	p = pulse{}
	p.isLost(counters{}, begun)
	p.isLost(counters{sent: 200}, begun.Add(5*time.Second))
	p.isLost(counters{sent: 400}, begun.Add(15*time.Second))
	if !p.isLost(counters{sent: 400}, begun.Add(25*time.Second)) || !p.isLost(counters{sent: 600}, begun.Add(45*time.Second)) {
		t.Error("well again without an answer")
	}
	if p.isLost(counters{sent: 800, received: 92}, begun.Add(65*time.Second)) {
		t.Error("lost after an answer")
	}
}

func TestAnswersOfOurServer(t *testing.T) {
	good := `{"session_id":"s","peer_public_key":"` + base64.StdEncoding.EncodeToString(make([]byte, 32)) +
		`","peer_endpoint":"203.0.113.9:51820","customer_inner_cidr":"10.66.0.2/32","region":"ch-zurich"}`
	with := func(from, to string) string { return string(bytes.Replace([]byte(good), []byte(from), []byte(to), 1)) }
	for _, is := range []struct {
		status int
		body   string
		want   error
	}{
		{201, good, nil},
		{201, `{}`, NobodyThere},
		{503, `{"code":"no_provider"}`, NobodyThere},
		{503, `{"error":"no_peer_available"}`, NobodyThere},
		{503, `{"code":"too_many_new","message":"x"}`, ManyNew},
		{503, `<html>`, ServiceDown},
		{429, ``, ShareUsed},
		{403, `{"code":"vpn_stopped"}`, Stopped},
		{403, `{"code":"network_stopped"}`, NetworkStopped},
		{403, `{"code":"else"}`, ServiceDown},
		{500, ``, ServiceDown},
		{302, ``, ServiceDown},
		// What would become a setting of the system has to be what it says.
		{201, with("10.66.0.2/32", "10.66.0.2/8"), Broken},
		{201, with("10.66.0.2/32", "8.8.8.8/32"), Broken},
		{201, with("10.66.0.2/32", "10.66.0.2/32 up; reboot"), Broken},
		{201, with("203.0.113.9:51820", "home.example:51820"), Broken},
		{201, with("203.0.113.9:51820", "203.0.113.9:0"), Broken},
		{201, with("AAAA", ""), Broken},
	} {
		got, err := readSession(is.status, []byte(is.body), "de-frankfurt")
		if !errors.Is(err, is.want) {
			t.Errorf("%d %s: %v, not %v", is.status, is.body, err, is.want)
		}
		if err == nil && (got.place != "ch-zurich" || got.at.String() != "203.0.113.9:51820" || got.own.String() != "10.66.0.2") {
			t.Errorf("%+v", got)
		}
	}
	if got, err := readSession(201, []byte(with("ch-zurich", "../x")), "de-frankfurt"); err != nil || got.place != "de-frankfurt" {
		t.Error("a place that is none", got.place, err)
	}
	// The other end is on the internet, never a device in the network of this computer.
	var at string
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, with("203.0.113.9:51820", at)) }))
	defer web.Close()
	s := newServer(web.URL, new(net.Dialer).DialContext)
	for address, want := range map[string]error{
		"203.0.113.9:51820": nil, "[2001:db8::1]:51820": nil,
		"192.168.1.1:53": NoAnswer, "10.66.0.1:51820": NoAnswer, "100.64.0.1:51820": NoAnswer, "127.0.0.1:22": NoAnswer, "169.254.169.254:80": NoAnswer,
		"224.0.0.251:5353": NoAnswer, "255.255.255.255:67": NoAnswer, "0.0.0.0:53": NoAnswer, "[::1]:22": NoAnswer, "[fe80::1]:53": NoAnswer, "[fd00::1]:53": NoAnswer,
		"[::ffff:192.168.1.1]:53": NoAnswer,
	} {
		at = address
		if got, err := s.session(t.Context(), who{}, "de-frankfurt", ""); !errors.Is(err, want) {
			t.Errorf("%s: %v %v, not %v", at, got.at, err, want)
		}
	}
}

func TestPlaces(t *testing.T) {
	file := filepath.Join(t.TempDir(), "zone.tab")
	if err := os.WriteFile(file, []byte("# zones\nCH\t+4723+00832\tEurope/Zurich\nUS\t+340308-1181434\tAmerica/Los_Angeles\tPacific\nBR\t-2332-04637\tAmerica/Sao_Paulo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := map[string]int{"us-virginia": 1, "us-california": 2, "de-frankfurt": 1, "it-milan": 1, "br-sao-paulo": 1, "aa-nowhere": 9}
	for zone, want := range map[string]string{"Europe/Zurich": "it-milan", "America/Los_Angeles": "us-california", "America/Sao_Paulo": "br-sao-paulo",
		"Mars/Base": "de-frankfurt", "": "de-frankfurt"} {
		if got := nearest(all, func() (string, string) { return zone, file }); got != want {
			t.Errorf("%q: %s, not %s", zone, got, want)
		}
	}
	nowhere := func() (string, string) { return "", "" }
	if got := nearest(map[string]int{"ch-zurich": 1, "at-vienna": 1}, nowhere); got != "at-vienna" {
		t.Error("no hub is there:", got)
	}
	if got := nearest(nil, nowhere); got != "" {
		t.Error("nothing is there:", got)
	}
	for id, want := range map[string]string{"de-frankfurt": "Frankfurt, DE", "za-cape-town": "Cape Town, ZA", "br-sao-paulo": "São Paulo, BR", "ch": "CH"} {
		if got := Name(id); got != want {
			t.Errorf("%s: %s", id, got)
		}
	}
}
