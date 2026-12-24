package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

var theLook = `the signing request is as it has to be: yes
SHA-256 of its public key: ` + sumOf(newKey) + `
certificates for distribution at Apple: 1
a certificate with the key of this request is there: no
`

const moreToRead = "there is more to read, in apple-says.txt in the folder of --out\n"

func sumOf(key *rsa.PrivateKey) string {
	return fmt.Sprintf("%x", sha256.Sum256(must(x509.MarshalPKIXPublicKey(&key.PublicKey))))
}

func in(days int) string { return now.AddDate(0, 0, days).Format(time.DateOnly) }

func before() string {
	return fmt.Sprintf("Certificates of the team before this run: 3\n  \"DEVELOPMENT\" until %s\n  \"DISTRIBUTION\" until %s\n  \"PASS_TYPE_ID\" until %s\n\nThe team in them: [\"TEAM123456\"]\n\n", in(300), in(199), in(100))
}

func TestLookMakesNothing(t *testing.T) {
	a := newApple(t)
	r := a.run(t, requestOf(newKey))
	want := "dry run: yes, nothing is made at Apple\n" + theLook + "this program would refuse --make now: no\n" +
		"one more can be ordered, as far as this program can see. Whether a place is free, Apple says only when it gets the order.\n" + moreToRead
	if r.code != 0 || r.text() != want || a.orders() != 0 {
		t.Errorf("exit code %d, %d orders:\n%s\nnot:\n%s", r.code, a.orders(), r.text(), want)
	}
	if !maps.Equal(r.files, map[string]string{notesFile: before()}) {
		t.Errorf("it keeps %q", r.files)
	}
}

func TestMakeOne(t *testing.T) {
	a := newApple(t)
	a.page = 2 // the list comes in several pages
	request := requestOf(newKey)
	r := a.run(t, request, "--make")
	want := "dry run: no\n" + theLook + "the order goes out now\ncertificates made: 1\nit is in certificate.cer in the folder of --out\n" + moreToRead
	if r.code != 0 || r.text() != want || a.made != 1 || len(a.requests) != 3 {
		t.Errorf("exit code %d, made %d after %d requests:\n%s\nnot:\n%s", r.code, a.made, len(a.requests), r.text(), want)
	}
	kept := before() + `The certificate in certificate.cer: Apple's id "CERT000004", serial number "0CCCCERT000004", valid until ` + in(365) + ", of the team [\"TEAM123456\"].\n\n"
	if len(r.files) != 2 || r.files[notesFile] != kept || !r.isFor(newKey) {
		t.Errorf("it keeps %q", r.files)
	}
	// The same request again: it finds that one, and orders none.
	for _, args := range [][]string{nil, {"--make"}} {
		r := a.run(t, request, args...)
		r.has(t, "a certificate with the key of this request is there: yes", "nothing was made at Apple", "it is now in certificate.cer")
		if r.code != exitStopped || a.made != 1 || a.orders() != 1 || !r.isFor(newKey) {
			t.Errorf("%v: exit code %d, made %d with %d orders, files %v", args, r.code, a.made, a.orders(), slices.Collect(maps.Keys(r.files)))
		}
	}
}

// guide returns the commands of the one block in the guide that has these words.
func guide(t *testing.T, words string) string {
	t.Helper()
	var found []string
	for _, part := range strings.Split(string(must(os.ReadFile("../../docs/how-to/sign-ad-hoc.md"))), "\n```bash\n")[1:] {
		if block, _, _ := strings.Cut(part, "\n```\n"); strings.Contains(block, words) {
			found = append(found, block)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the guide has %d blocks with %q", len(found), words)
	}
	return found[0]
}

// Look and order say which request they hold, in the sum that the guide lets its owner compute: from
// the request, and from the key.
func TestSumOfTheRequest(t *testing.T) {
	for _, key := range []*rsa.PrivateKey{newKey, oldKey} {
		request, dir := requestOf(key), t.TempDir()
		for name, content := range map[string]string{"request.pem": request, "distribution.key": p8(key)} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		c := exec.Command("bash", "-o", "pipefail", "-c", guide(t, "openssl dgst"))
		c.Dir = dir
		lines := strings.Fields(string(must(c.Output()))) // twice a sum and a name
		if len(lines) != 4 || lines[0] != lines[2] {
			t.Fatalf("the two commands say %q", lines)
		}
		theirs := lines[0]
		for _, args := range [][]string{nil, {"--make"}} {
			if r := newApple(t).run(t, request, args...); len(theirs) != 64 || !strings.Contains(r.out, "\nSHA-256 of its public key: "+theirs+"\n") {
				t.Errorf("%v: the sum is not %s:\n%s", args, theirs, r.out)
			}
		}
	}
}

// An order wants the sum from the look, so nobody orders who has not read it, or for another request.
func TestOrderWantsTheSum(t *testing.T) {
	right := sumOf(newKey)
	for _, sum := range []string{"", sumOf(oldKey), right[:63], right + "0", right + " ", strings.ToUpper(right)} {
		a := newApple(t)
		r := a.run(t, requestOf(newKey), "--make", "--sum", sum)
		if r.has(t, "--sum is missing, or it is not the SHA-256"); r.code != exitUsage || len(a.requests) > 0 || strings.Contains(r.text(), right) {
			t.Errorf("%q: exit code %d after %d requests: %s", sum, r.code, len(a.requests), r.text())
		}
	}
	a := newApple(t)
	if wrong, look := a.run(t, requestOf(newKey), "--sum", sumOf(oldKey)), a.run(t, requestOf(newKey), "--sum", right); wrong.code != exitUsage || look.code != 0 || a.orders() > 0 {
		t.Errorf("a look: exit codes %d and %d, %d orders", wrong.code, look.code, a.orders())
	}
}

// The first step of the guide never writes over a key, wherever and however often somebody types it.
func TestGuideKeepsTheKey(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	here := filepath.Join(home, "repository")
	typed := "#!/bin/sh\nexec '" + must(exec.LookPath("openssl")) + "' \"$@\" -passout \"pass:$TYPED\"\n" // for the one who types the password
	step := guide(t, "-keyout distribution.key")
	key, request := filepath.Join(home, "onecert", "distribution.key"), filepath.Join(home, "onecert", "request.pem")
	if err := errors.Join(os.Mkdir(here, 0o700), os.WriteFile(filepath.Join(bin, "openssl"), []byte(typed), 0o700),
		os.Mkdir(filepath.Dir(key), 0o700), os.WriteFile(key, nil, 0o600)); err != nil { // openssl leaves this behind after a password that it refuses
		t.Fatal(err)
	}
	do := func(commands, password string) string {
		c := exec.Command("bash", "-c", commands)
		c.Dir, c.Env = here, []string{"HOME=" + home, "PATH=" + bin + ":" + os.Getenv("PATH"), "TYPED=" + password}
		out, _ := c.CombinedOutput()
		if left := must(os.ReadDir(here)); len(left) > 0 {
			t.Fatalf("%v lands where somebody stood", left)
		}
		return string(out)
	}
	do(step, "a password")
	first := [2]string{string(must(os.ReadFile(key))), string(must(os.ReadFile(request)))}
	if !strings.Contains(first[0], "ENCRYPTED PRIVATE KEY") || must(os.Stat(key)).Mode().Perm() != 0o600 {
		t.Fatal("there is no key that has a password and is for its owner alone")
	}
	if _, err := readRequest(request); err != nil {
		t.Fatal(err)
	}
	for _, again := range []string{step, step + "\n" + step} { // in a new terminal, and in the same one
		said := do(again, "another password")
		if now := [2]string{string(must(os.ReadFile(key))), string(must(os.ReadFile(request)))}; now != first || !strings.Contains(said, "There is a key already") {
			t.Errorf("the key or the request is another one now. It says: %s", said)
		}
	}
}

// If Apple refuses, that is the end: no second order and no further look.
func TestAppleRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		places       int
		answer, want string
	}{
		"no place is free":      {places: 1, want: "Apple answers 409, ENTITY_ERROR"},
		"not with this key":     {places: 3, answer: denied, want: "Apple answers 403, FORBIDDEN_ERROR"},
		"too many requests":     {places: 3, answer: limited, want: "Apple answers 429, RATE_LIMIT_EXCEEDED"},
		"with somebody's words": {places: 3, answer: `409 {"errors":[{"code":"MARKER WORDS"},{"code":"ENTITY_ERROR","source":{"pointer":"/data/Some Person"}}]}`, want: "Apple answers 409, ENTITY_ERROR\n"},
		"it does not like it":   {places: 3, answer: `422 {"errors":[{"code":"ENTITY_UNPROCESSABLE","detail":"MARKER"}]}`, want: "Apple answers 422, ENTITY_UNPROCESSABLE"},
	} {
		a := newApple(t)
		if a.places = c.places; c.answer != "" {
			a.answers["POST"] = []string{c.answer}
		}
		r := a.run(t, requestOf(newKey), "--make")
		r.has(t, "nothing was made at Apple:\n"+c.want)
		if r.code != exitStopped || a.made != 0 || a.orders() != 1 || len(a.requests) != 2 || len(r.waits) != 0 {
			t.Errorf("%s: exit code %d, made %d, %d requests, %d waits", name, r.code, a.made, len(a.requests), len(r.waits))
		}
		words := "MARKER"
		if c.answer == "" {
			words = "You already have a current Distribution certificate or a pending certificate request."
		}
		if kept := r.files[notesFile]; len(r.files) != 1 || !strings.Contains(kept, "POST /v1/certificates: "+c.want[14:17]) || !strings.Contains(kept, words) {
			t.Errorf("%s: Apple's words are not kept: %q", name, r.files)
		}
	}
}

// An answer that is not clear: there is no second order, and only a list says whether it is there.
func TestAnswerThatIsNotClear(t *testing.T) {
	content := func(key *rsa.PrivateKey, days int) string {
		return base64.StdEncoding.EncodeToString(certified(&key.PublicKey, days))
	}
	made := func(kind, content, until string) string {
		return `201 {"data":{"type":"certificates","id":"C9","attributes":{"certificateType":"` + kind + `","expirationDate":"` + until + `","certificateContent":"` + content + `"}}}`
	}
	const until = "2027-12-25T12:00:00.000+0000"
	for name, answer := range map[string]string{
		"lost": lost, "cut": cut, "an outage": busy, "gone": gone, "500 in Apple's form": `500 {"errors":[{"code":"UNEXPECTED_ERROR"}]}`,
		"200": "200 {}", "202": "202 {}", "204": "204 ", "a redirect": "307 https://" + appleHost + list,
		"201 without a word": "201 ", "201 and a page": "201 <html>", "201 and nothing made": `201 {"data":{}}`,
		"another kind":          made("IOS_DISTRIBUTION", content(newKey, 365), until),
		"for another key":       made(distribution, content(oldKey, 365), until),
		"one that has ended":    made(distribution, content(newKey, -1), until),
		"one that is none":      made(distribution, "MIIB", until),
		"a time that is none":   made(distribution, content(newKey, 365), "soon"),
		"400 of somebody else":  "400 <html>",
		"408 of somebody else":  "408 ",
		"408 with a code":       `408 {"errors":[{"code":"REQUEST_TIMEOUT"}]}`,
		"404 with a code":       `404 {"errors":[{"code":"NOT_FOUND"}]}`,
		"403 of a wall between": `403 {"message":"MARKER"}`,
	} {
		for _, there := range []int{0, 1, 2} { // not at all, one, or two with this key
			a := newApple(t)
			a.answers["POST"] = []string{answer}
			r := a.runWith(t, t.Context(), func(next http.RoundTripper) http.RoundTripper {
				return tripper(func(q *http.Request) (*http.Response, error) {
					answer, err := next.RoundTrip(q)
					if q.Method == http.MethodPost {
						a.mu.Lock()
						defer a.mu.Unlock()
						for a.made < there { // Apple has made it, although it did not say so
							a.made++
							a.add(distribution, certified(&newKey.PublicKey, 365), 365)
						}
					}
					return answer, err
				})
			}, requestOf(newKey), "--make")
			r.has(t, "Apple's answer to the order is not clear. No second one is sent.")
			if a.orders() != 1 {
				t.Errorf("%s: %d orders", name, a.orders())
			}
			if a.made == 1 {
				if r.code != 0 || !r.isFor(newKey) || !strings.Contains(r.out, "certificates made: 1\n") {
					t.Errorf("%s, and it is there: exit code %d: %s", name, r.code, r.text())
				}
				continue
			}
			r.has(t, "nobody can say whether a certificate was made", "Look at Apple's website (Certificates) before this is started again")
			if waits := map[int]int{0: tries - 1, 2: 0}[a.made]; r.code != exitUnsure || len(r.files) != 1 || len(r.waits) != waits || strings.Contains(r.out, "certificates made") {
				t.Errorf("%s, and %d are there: exit code %d after %d waits, %d files: %s", name, a.made, r.code, len(r.waits), len(r.files), r.text())
			}
			if odd := strings.HasPrefix(answer, "201 {") && !strings.Contains(answer, "soon"); odd != strings.Contains(r.files[notesFile], "Apple's answer to the order: Apple's id ") {
				t.Errorf("%s: it keeps %q", name, r.files)
			}
			if strings.Contains(r.text(), "try again") || strings.Contains(r.text(), "nothing was made") {
				t.Errorf("%s: it gives a wrong word: %s", name, r.text())
			}
		}
	}
}

// An answer that breaks off is none, also if what has come reads like one.
func TestAnswerThatBreaksOff(t *testing.T) {
	a := newApple(t)
	r := a.runWith(t, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(q *http.Request) (*http.Response, error) {
			answer, err := next.RoundTrip(q)
			if err == nil && q.Method == http.MethodPost { // it is made, and somebody in between says no
				_ = answer.Body.Close()
				said := strings.NewReader(`{"errors":[{"code":"ENTITY_ERROR"}]}`)
				answer.StatusCode, answer.Body = http.StatusConflict, io.NopCloser(io.MultiReader(said, iotest.ErrReader(io.ErrUnexpectedEOF)))
			}
			return answer, err
		})
	}, requestOf(newKey), "--make")
	if r.has(t, "Apple's answer to the order is not clear", "certificates made: 1"); r.code != 0 || a.orders() != 1 || !r.isFor(newKey) {
		t.Errorf("exit code %d, %d orders: %s", r.code, a.orders(), r.text())
	}
}

// Apple's list may show a new certificate a moment later.
func TestLateList(t *testing.T) {
	for hidden, want := range map[int]int{1: 0, tries - 1: 0, tries: exitUnsure} {
		a := newApple(t)
		a.answers["POST"], a.hide = []string{lost}, hidden
		if r := a.run(t, requestOf(newKey), "--make"); r.code != want || r.isFor(newKey) != (want == 0) || a.orders() != 1 {
			t.Errorf("hidden %d times: exit code %d, %d orders: %s", hidden, r.code, a.orders(), r.text())
		}
	}
}

// The run is ended from outside before, during and after the order.
func TestEndedFromOutside(t *testing.T) {
	for _, c := range []struct {
		at, code, orders int
		text             string
	}{
		{1, exitStopped, 0, "nothing was made at Apple"},
		{2, exitUnsure, 1, "nobody can say whether a certificate was made: this program was ended from outside"},
	} {
		a := newApple(t)
		ctx, end := context.WithCancel(t.Context())
		n := 0
		r := a.runWith(t, ctx, func(next http.RoundTripper) http.RoundTripper {
			return tripper(func(q *http.Request) (*http.Response, error) {
				if n++; n != c.at {
					return next.RoundTrip(q)
				}
				defer end()
				answer, err := next.RoundTrip(q)
				if err == nil {
					_ = answer.Body.Close()
				}
				return nil, errors.Join(errors.New("cut"), err)
			})
		}, requestOf(newKey), "--make")
		if r.has(t, c.text); r.code != c.code || a.orders() != c.orders || !strings.Contains(r.files[notesFile]+r.err, c.text) {
			t.Errorf("ended at request %d: exit code %d, %d orders: %s", c.at, r.code, a.orders(), r.text())
		}
	}
	// Between the look and the order: nothing has gone out.
	a := newApple(t)
	ctx, end := context.WithCancel(t.Context())
	r := a.runWith(t, ctx, func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(q *http.Request) (*http.Response, error) {
			answer, err := next.RoundTrip(q)
			if err != nil {
				return nil, err
			}
			answer.Body = &endsAtEnd{answer.Body, end}
			return answer, nil
		})
	}, requestOf(newKey), "--make")
	if r.has(t, "nothing was made at Apple"); r.code != exitStopped || a.orders() != 0 {
		t.Errorf("exit code %d, %d orders: %s", r.code, a.orders(), r.text())
	}
}

// endsAtEnd ends the run once an answer is read.
type endsAtEnd struct {
	io.ReadCloser
	end func()
}

func (e *endsAtEnd) Close() error { defer e.end(); return e.ReadCloser.Close() }

func TestRequestIsRefused(t *testing.T) {
	good := requestOf(newKey)
	body := strings.Join(strings.Split(good, "\n")[1:4], "\n")
	block := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	strange := must(rsa.GenerateKey(rand.Reader, 2048))
	forged, _ := pem.Decode([]byte(good))
	at := strings.Index(string(forged.Bytes), string(newKey.N.Bytes()))
	copy(forged.Bytes[at:], strange.N.Bytes())
	unsigned := block("CERTIFICATE REQUEST", forged.Bytes)
	const holdsKey, notOne = "holds a private key", "is not one signing request (PEM, BEGIN CERTIFICATE REQUEST) and nothing else"
	for name, c := range map[string]struct{ content, want string }{
		"a private key":                     {p8(newKey), holdsKey},
		"a private key of RSA":              {block("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(newKey)), holdsKey},
		"a private key with a password":     {block("ENCRYPTED PRIVATE KEY", []byte("x")), holdsKey},
		"a private key of openssh":          {block("OPENSSH PRIVATE KEY", []byte("x")), holdsKey},
		"a request and then its key":        {good + p8(newKey), holdsKey},
		"a key and then its request":        {p8(newKey) + good, holdsKey},
		"a key in small letters":            {good + strings.ToLower(p8(newKey)), holdsKey},
		"nothing":                           {"", notOne},
		"no PEM":                            {body, notOne},
		"a key as Apple's Keychain has it":  {string(must(x509.MarshalPKCS8PrivateKey(newKey))), notOne},
		"two requests":                      {good + requestOf(otherKey), notOne},
		"a broken one and then a request":   {"-----BEGIN CERTIFICATE REQUEST-----\n" + good, notOne},
		"text in front":                     {"Subject: Some Person\n" + good, notOne},
		"text behind":                       {good + "Some Person\n", notOne},
		"a header":                          {strings.Replace(good, "-----\n", "-----\nSubject: Some Person\n\n", 1), notOne},
		"a certificate":                     {block("CERTIFICATE", certified(&newKey.PublicKey, 9)), notOne},
		"a public key":                      {block("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(&newKey.PublicKey))), notOne},
		"a request that is none":            {block("CERTIFICATE REQUEST", []byte("x")), "cannot be read"},
		"a key of 3072 bits":                {requestOf(must(rsa.GenerateKey(rand.Reader, 3072))), "is not RSA with 2048 bits"},
		"a key of 1024 bits":                {requestOf(must(rsa.GenerateKey(rand.Reader, 1024))), "is not RSA with 2048 bits"},
		"a key that is not of RSA":          {requestOf(must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))), "is not RSA with 2048 bits"},
		"with a key that did not sign it":   {unsigned, "is not signed by its own key"},
		"a key far behind it":               {good + strings.Repeat("\n", 64<<10) + p8(newKey), "is too long"},
		"a request with a lot of blank end": {good + strings.Repeat("\n", 1000), ""},
		"the old name of a request":         {strings.ReplaceAll(good, "CERTIFICATE REQUEST", "NEW CERTIFICATE REQUEST"), ""},
	} {
		a := newApple(t)
		r := a.run(t, c.content, "--make")
		if c.want == "" {
			if r.code != 0 || a.made != 1 {
				t.Errorf("%s: exit code %d: %s", name, r.code, r.text())
			}
			continue
		}
		if r.has(t, c.want); r.code != exitUsage || len(a.requests) != 0 || len(r.files) != 0 {
			t.Errorf("%s: exit code %d after %d requests, %d files", name, r.code, len(a.requests), len(r.files))
		}
	}
	for _, name := range []string{"MARKER", t.TempDir()} { // not there, and a folder
		if _, err := readRequest(name); err == nil || err.Error() != "--request names no file that can be read" {
			t.Errorf("%v", err)
		}
	}
}

// What Apple gets is the request and nothing that stands around it.
func TestOrder(t *testing.T) {
	file := filepath.Join(t.TempDir(), "request.pem")
	text := requestOf(newKey)
	if err := os.WriteFile(file, []byte("\n"+strings.ReplaceAll(text, "\n", "\r\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := string(must(readRequest(file)).order())
	want := `{"data":{"attributes":{"certificateType":"DISTRIBUTION","csrContent":` + string(must(json.Marshal(text))) + `},"type":"certificates"}}`
	if got != want {
		t.Errorf("the order is\n%s\nnot\n%s", got, want)
	}
}

// A key that has a certificate already, of whatever kind, is not a new one.
func TestKeyThatHasACertificate(t *testing.T) {
	for name, c := range map[string]struct {
		kinds []string
		days  int
		taken bool
	}{
		"one for distribution":  {[]string{distribution}, 300, true},
		"one that has ended":    {[]string{distribution}, -1, false},
		"one of the older kind": {[]string{"IOS_DISTRIBUTION"}, 300, false},
		"one for development":   {[]string{"DEVELOPMENT"}, 300, false},
		"one of a new kind":     {[]string{"MARKER"}, 300, false},
		"two":                   {[]string{distribution, distribution}, 300, false},
	} {
		a := newApple(t)
		for _, kind := range c.kinds {
			a.add(kind, certified(&newKey.PublicKey, c.days), c.days)
		}
		for _, args := range [][]string{nil, {"--make"}} {
			r := a.run(t, requestOf(newKey), args...)
			r.has(t, "a certificate with the key of this request is there: yes", "nothing was made at Apple", map[bool]string{true: "ake a new key and a new request", false: "Nothing more is to be ordered. A person has to look"}[len(c.kinds) == 1])
			if said := strings.Contains(r.out, "this program would refuse --make now: yes\n"); said != (args == nil) {
				t.Errorf("%s, %v: it says beforehand that it would refuse: %v", name, args, said)
			}
			if r.code != exitStopped || a.orders() != 0 || r.isFor(newKey) != c.taken || len(r.files) != map[bool]int{true: 2, false: 1}[c.taken] {
				t.Errorf("%s, %v: exit code %d, %d orders, %d files", name, args, r.code, a.orders(), len(r.files))
			}
		}
	}
}

// One second certificate and no further one: with another number nothing is ordered, and the look says
// so beforehand.
func TestOnlyASecondOne(t *testing.T) {
	const ios, managed = "IOS_DISTRIBUTION", "DISTRIBUTION_MANAGED"
	for _, c := range []struct {
		kinds []string
		days  int
		count int
	}{
		{nil, 300, 0},
		{[]string{"DEVELOPMENT", "PASS_TYPE_ID"}, 300, 0},
		{[]string{distribution}, 300, 1},
		{[]string{ios}, 300, 1},
		{[]string{managed}, 300, 1},
		{[]string{distribution, "DEVELOPMENT", "IOS_DEVELOPMENT", "PASS_TYPE_ID", "MAC_APP_DISTRIBUTION", "DEVELOPER_ID_APPLICATION"}, 300, 1},
		{[]string{distribution, distribution}, 300, 2},
		{[]string{distribution, ios}, 300, 2},
		{[]string{distribution, managed}, 300, 2},
		{[]string{distribution, distribution}, -1, 2}, // they have ended, and Apple still shows them
		{[]string{distribution, ios, managed}, 300, 3},
	} {
		a := newApple(t)
		a.certificates, a.places = nil, 9 // Apple would give one more
		for _, kind := range c.kinds {
			a.add(kind, certified(&oldKey.PublicKey, c.days), c.days)
		}
		refused := fmt.Sprintf("nothing was made at Apple:\nthe team has %d certificates for distribution, and this program orders one only for a team that has exactly 1.", c.count)
		look, order := a.run(t, requestOf(newKey)), a.run(t, requestOf(newKey), "--make")
		if c.count != 1 {
			look.has(t, "this program would refuse --make now: yes\n", refused)
			if order.has(t, refused); look.code != exitStopped || order.code != exitStopped || a.orders() != 0 {
				t.Errorf("%v: exit codes %d and %d, %d orders", c.kinds, look.code, order.code, a.orders())
			}
			continue
		}
		look.has(t, "this program would refuse --make now: no\n")
		if look.code != 0 || order.code != 0 || a.made != 1 {
			t.Errorf("%v: exit codes %d and %d, made %d", c.kinds, look.code, order.code, a.made)
		}
		// And then never again, also for another key.
		again := a.run(t, requestOf(must(rsa.GenerateKey(rand.Reader, 2048))), "--make")
		if again.has(t, "the team has 2 certificates for distribution"); again.code != exitStopped || a.made != 1 || a.orders() != 1 {
			t.Errorf("%v, a second start: exit code %d, made %d with %d orders", c.kinds, again.code, a.made, a.orders())
		}
	}
}

// Nothing is ordered for a list that may lack the certificate that matters.
func TestListThatIsNotWhole(t *testing.T) {
	const page = `200 {"data":[%s],"links":{},"meta":{"paging":{"total":%d,"limit":200}}}`
	one := func(id, content string) string {
		return `{"type":"certificates","id":"` + id + `","attributes":{"certificateType":"DISTRIBUTION","expirationDate":"2027-01-01T00:00:00Z","certificateContent":` + content + `}}`
	}
	good := `"` + base64.StdEncoding.EncodeToString(certified(&oldKey.PublicKey, 9)) + `"`
	for name, c := range map[string]struct {
		total  func(int) any
		answer string
		want   string
		waits  int
	}{
		"no number":                 {total: func(int) any { return nil }, want: "the list of the certificates comes without their number"},
		"one more than it shows":    {total: func(n int) any { return n + 1 }, want: "Apple says 4 and shows 3", waits: tries - 1},
		"less than it shows":        {total: func(int) any { return 0 }, want: "Apple says 0 and shows 3", waits: tries - 1},
		"one two times":             {answer: fmt.Sprintf(page, one("C1", good)+","+one("C1", good), 2), want: "Apple says 2 and shows 1", waits: tries - 1},
		"one without an id":         {answer: fmt.Sprintf(page, one("C1", good)+","+one("", good), 2), want: "Apple says 2 and shows 1", waits: tries - 1},
		"one without content":       {answer: fmt.Sprintf(page, one("C1", "null"), 1), want: "comes without a content that can be read"},
		"one that is a number":      {answer: fmt.Sprintf(page, one("C1", `"AgEB"`), 1), want: "comes without a content that can be read"},
		"one with half a content":   {answer: fmt.Sprintf(page, one("C1", good[:401]+`"`), 1), want: "comes without a content that can be read"},
		"one with more behind it":   {answer: fmt.Sprintf(page, one("C1", `"MAAwAA=="`), 1), want: "comes without a content that can be read"},
		"a content that is no text": {answer: fmt.Sprintf(page, one("C1", `"?"`), 1), want: "is not what Apple documents"},
		"a page of an outage":       {answer: "200 <html>", want: "is not what Apple documents"},
		"it refuses":                {answer: denied, want: "Apple answers 403"},
		"an outage that stays":      {answer: busy, want: "Apple answers 503", waits: tries - 1},
		"a list of another machine": {answer: `200 {"data":[],"links":{"next":"https://example.org/v1/certificates"}}`, want: "this program does not send anything to another address"},
		"a list of something else":  {answer: `200 {"data":[],"links":{"next":"/v1/devices"}}`, want: "this program does not send a request"},
		"a redirect":                {answer: "302 https://" + appleHost + list, want: "follows no redirect"},
	} {
		a := newApple(t)
		if a.total = c.total; c.answer != "" {
			a.answers["GET"] = slices.Repeat([]string{c.answer}, 200)
		}
		r := a.run(t, requestOf(newKey), "--make")
		r.has(t, "nothing was made at Apple", c.want)
		if odd := strings.Contains(c.want, "comes without a content"); odd != strings.Contains(r.files[notesFile], `This one: Apple's id "C1", kind "DISTRIBUTION"`) {
			t.Errorf("%s: it keeps %q", name, r.files)
		}
		if c.total != nil && !strings.Contains(r.files[notesFile], "Shown by Apple") {
			t.Errorf("%s: it does not keep what it was shown: %q", name, r.files)
		}
		if r.code != exitStopped || a.orders() != 0 || len(r.waits) != c.waits {
			t.Errorf("%s: exit code %d, %d orders, %d waits: %s", name, r.code, a.orders(), len(r.waits), r.text())
		}
	}
	// A list without an end.
	a := newApple(t)
	a.answers["GET"] = slices.Repeat([]string{`200 {"data":[],"links":{"next":"/v1/certificates?fields%5Bcertificates%5D=certificateType,serialNumber,expirationDate,certificateContent"}}`}, 200)
	if r := a.run(t, requestOf(newKey), "--make"); r.code != exitStopped || len(a.requests) != 100 {
		t.Errorf("exit code %d after %d requests: %s", r.code, len(a.requests), r.text())
	}
	// Only for a moment: it reads again and goes on, longer each time.
	a = newApple(t)
	a.answers["GET"] = []string{busy, limited, gone, busy, busy}
	r := a.run(t, requestOf(newKey), "--make")
	if r.code != 0 || a.made != 1 || len(r.waits) != 5 {
		t.Fatalf("exit code %d, made %d after %d waits: %s", r.code, a.made, len(r.waits), r.text())
	}
	for i, w := range r.waits {
		if least := time.Second << i; w < least || w >= 2*least {
			t.Errorf("wait %d is %v", i+1, w)
		}
	}
}

// Whatever goes wrong at whatever request, with the certificate made or not: never two orders,
// "0" only with the file, and "nothing was made" only if that is so.
func TestEveryFaultAtEveryRequest(t *testing.T) {
	faults := []string{busy, limited, denied, lost, cut, gone, "200 {}", "201 {}", "204 ", "302 /v1/certificates", "400 <html>", "404 ", "409 {}",
		`409 {"errors":[{"code":"ENTITY_ERROR"}]}`, `200 {"data":[],"links":{},"meta":{"paging":{"total":0,"limit":200}}}`}
	codes := map[int]int{}
	for _, first := range faults {
		for at := 1; at <= 4; at++ {
			for _, then := range append(slices.Clone(faults), "") {
				if testing.Short() && then != "" && then != first {
					continue
				}
				a, n := newApple(t), 0
				r := a.runWith(t, t.Context(), func(next http.RoundTripper) http.RoundTripper {
					return tripper(func(q *http.Request) (*http.Response, error) {
						if n++; n == at {
							a.answers[q.Method] = []string{first}
						} else if n == at+1 && then != "" {
							a.answers[q.Method] = []string{then}
						}
						return next.RoundTrip(q)
					})
				}, requestOf(newKey), "--make")
				codes[r.code]++
				what := fmt.Sprintf("%q at request %d and then %q: exit code %d, made %d: %s", first, at, then, r.code, a.made, r.text())
				switch {
				case a.orders() > 1:
					t.Errorf("%d orders: %s", a.orders(), what)
				case r.code == 0 && (a.made != 1 || !r.isFor(newKey)):
					t.Errorf("no certificate, and it says that all is well: %s", what)
				case r.code == exitStopped && a.made != 0 || strings.Contains(r.text(), "nothing was made") && a.made != 0:
					t.Errorf("one is made, and it says that none is: %s", what)
				case r.code == exitUnsure && a.orders() != 1:
					t.Errorf("no order was sent, and it does not know that: %s", what)
				case r.code == exitUsage || r.code == exitMade:
					t.Error(what)
				}
				// The next run with the same request makes no second one of what is there.
				made := a.made
				a.answers = map[string][]string{}
				if next := a.run(t, requestOf(newKey), "--make"); made == 1 && (a.made != 1 || !next.isFor(newKey)) || made == 0 && next.code != 0 {
					t.Errorf("the next run: exit code %d, made %d, after %s", next.code, a.made, what)
				}
			}
		}
	}
	t.Logf("exit codes %v", codes)
}

func TestFolder(t *testing.T) {
	a, top := newApple(t), t.TempDir()
	clone, full, closed := filepath.Join(top, "clone"), filepath.Join(top, "full"), filepath.Join(top, "closed")
	second, nowhere := filepath.Join(top, "second"), filepath.Join(top, "nowhere") // a second work tree has a file .git
	if err := errors.Join(os.MkdirAll(filepath.Join(clone, ".git"), 0o755), os.Symlink(clone, filepath.Join(top, "link")),
		os.Mkdir(second, 0o755), os.WriteFile(filepath.Join(second, ".git"), []byte("gitdir: elsewhere"), 0o600), os.Symlink(filepath.Join(top, "gone"), nowhere),
		os.Mkdir(full, 0o755),
		os.WriteFile(filepath.Join(full, certificateFile), []byte("old"), 0o600), os.Mkdir(closed, 0o500), os.WriteFile(filepath.Join(top, "file"), nil, 0o600),
		os.WriteFile(filepath.Join(top, "request.pem"), []byte(requestOf(newKey)), 0o600)); err != nil {
		t.Fatal(err)
	}
	env := testEnv()
	for dir, c := range map[string]struct {
		code int
		want string
	}{
		clone:                             {exitUsage, "inside of a Git work tree"},
		filepath.Join(clone, "new"):       {exitUsage, "inside of a Git work tree"},
		filepath.Join(top, "link", "new"): {exitUsage, "inside of a Git work tree"},
		filepath.Join(second, "new"):      {exitUsage, "inside of a Git work tree"},
		nowhere:                           {exitUsage, "inside of a Git work tree"},
		full:                              {exitUsage, "is not empty"},
		filepath.Join(top, "file"):        {exitUsage, "is no folder that can be read"},
		closed:                            {exitStopped, "could not be written to the folder of --out"},
	} {
		for _, args := range [][]string{nil, {"--make", "--sum", sumOf(newKey)}} {
			var out, errs strings.Builder
			p := &program{out: &out, err: &errs, now: func() time.Time { return now }, getenv: func(n string) string { return env[n] }, apple: tripper(func(*http.Request) (*http.Response, error) {
				t.Errorf("%s: Apple was asked", dir)
				return nil, errors.New("no")
			})}
			code := p.run(t.Context(), append([]string{"--request", filepath.Join(top, "request.pem"), "--out", dir}, args...))
			if code != c.code || !strings.Contains(errs.String(), c.want) {
				t.Errorf("%s: exit code %d: %s", dir, code, errs.String())
			}
		}
	}
	if len(a.requests) != 0 || string(must(os.ReadFile(filepath.Join(full, certificateFile)))) != "old" {
		t.Error("the old file is changed")
	}
	if !strings.Contains(string(must(os.ReadFile("../../.gitignore"))), "\n/cmd/onecert/onecert\n") {
		t.Error(".gitignore does not name the program")
	}
}

// The disk is full after the order: it says that one is made, with an exit code of its own.
func TestCertificateThatCannotBeWritten(t *testing.T) {
	for name, want := range map[string]string{
		certificateFile: "the certificate is made, but certificate.cer could not be written to the folder of --out. A look with the same request and another folder writes it down",
		notesFile:       "the certificate is made and in certificate.cer, but apple-says.txt could not be written to the folder of --out",
	} {
		a, folder := newApple(t), filepath.Join(t.TempDir(), "out")
		r := a.runWith(t, t.Context(), func(next http.RoundTripper) http.RoundTripper {
			return tripper(func(q *http.Request) (*http.Response, error) {
				answer, err := next.RoundTrip(q)
				if q.Method == http.MethodPost { // a folder of that name takes the place of the file
					_ = os.Remove(filepath.Join(folder, name))
					if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
						t.Error(err)
					}
				}
				return answer, err
			})
		}, requestOf(newKey), "--make", "--out", folder)
		if r.has(t, "certificates made: 1", want); r.code != exitMade || strings.Contains(r.text(), "nothing was made") {
			t.Errorf("%s: exit code %d: %s", name, r.code, r.text())
		}
	}
}

// If the folder takes nothing any more, no order goes out.
func TestNoOrderWithoutAMark(t *testing.T) {
	a, folder := newApple(t), filepath.Join(t.TempDir(), "out")
	r := a.runWith(t, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(q *http.Request) (*http.Response, error) {
			if err := os.MkdirAll(filepath.Join(folder, notesFile), 0o700); err != nil {
				t.Error(err)
			}
			return next.RoundTrip(q)
		})
	}, requestOf(newKey), "--make", "--out", folder)
	if r.has(t, "nothing was made at Apple:\napple-says.txt could not be written"); r.code != exitStopped || a.orders() != 0 || strings.Contains(r.out, "goes out") {
		t.Errorf("exit code %d, %d orders: %s", r.code, a.orders(), r.text())
	}
}

func TestCalls(t *testing.T) {
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{nil, exitUsage, "--request and --out are needed"},
		{[]string{"--request", "x"}, exitUsage, "--request and --out are needed"},
		{[]string{"--out", "x"}, exitUsage, "--request and --out are needed"},
		{[]string{"make"}, exitUsage, "a word without an option"},
		{[]string{"--revoke"}, exitUsage, "not defined"},
		{[]string{"--help"}, 0, "order one Apple Distribution certificate"},
	} {
		var out, errs strings.Builder
		p := &program{out: &out, err: &errs, getenv: func(string) string { return "" }}
		if code := p.run(t.Context(), c.args); code != c.code || !strings.Contains(out.String()+errs.String(), c.want) {
			t.Errorf("%v: exit code %d: %s%s", c.args, code, out.String(), errs.String())
		}
	}
}
