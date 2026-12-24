package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// now is the time in all tests.
var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

const (
	testKeyID  = "KEYIDSECRET"
	testIssuer = "issuer-0000-secret"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

var (
	testKey = must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)) // of App Store Connect
	// The keys of requests and certificates.
	newKey, oldKey, otherKey = must(rsa.GenerateKey(rand.Reader, 2048)), must(rsa.GenerateKey(rand.Reader, 2048)), must(rsa.GenerateKey(rand.Reader, 2048))
)

// p8 is a private key as Apple gives it.
func p8(key any) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))}))
}

func testEnv() map[string]string {
	return map[string]string{issuerName: testIssuer, keyIDName: testKeyID, keyName: base64.StdEncoding.EncodeToString([]byte(p8(testKey)))}
}

// requestOf is a signing request as openssl and Apple's Keychain make it.
func requestOf(key crypto.Signer) string {
	form := &x509.CertificateRequest{Subject: pkix.Name{CommonName: "Some Person"}, EmailAddresses: []string{"person@example.org"}}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: must(x509.CreateCertificateRequest(rand.Reader, form, key))}))
}

// certified is the content of a certificate for a key, good for so many days from now.
func certified(key crypto.PublicKey, days int) []byte {
	form := &x509.Certificate{SerialNumber: big.NewInt(0xCCC03), Subject: pkix.Name{CommonName: "Apple Distribution: Some Person", OrganizationalUnit: []string{"TEAM123456"}},
		NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(0, 0, days)}
	return must(x509.CreateCertificate(rand.Reader, form, form, key, otherKey))
}

// apple is a stand-in for Apple's API. It does what the documentation of the App Store Connect API
// says, and only for certificates. That it refuses one more with 409, in which words, and that
// DISTRIBUTION_MANAGED exists is from answers that others have published.
type apple struct {
	t *testing.T

	mu           sync.Mutex
	certificates []map[string]any
	page         int                 // the most entries in one page
	places       int                 // for DISTRIBUTION
	answers      map[string][]string // "GET" or "POST": what to answer instead, once for each entry
	hide         int                 // so many lists do not show yet what was made
	total        func(int) any       // what it says instead of the true number

	made     int
	shown    int // how many of the certificates a list shows while hide is not over
	requests []*http.Request
	tokens   []string
}

// What it answers instead. A status and a body are answered as they are, and nothing is made.
const (
	busy    = `503 <html>outage`
	limited = `429 {"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"MARKER","detail":"MARKER"}]}`
	denied  = `403 {"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"MARKER","detail":"The API key of Some Person does not allow MARKER"}]}`
	lost    = "lost" // it does what was asked and answers 500
	cut     = "cut"  // the same, and ends the connection
	gone    = "gone" // it does nothing and ends the connection
)

func newApple(t *testing.T) *apple {
	a := &apple{t: t, page: 200, places: 3, answers: map[string][]string{}}
	a.add("DEVELOPMENT", certified(&otherKey.PublicKey, 300), 300)
	a.add(distribution, certified(&oldKey.PublicKey, 199), 199)
	a.add("PASS_TYPE_ID", certified(&otherKey.PublicKey, 100), 100)
	return a
}

func (a *apple) add(kind string, content []byte, days int) map[string]any {
	id := fmt.Sprintf("CERT%06d", len(a.certificates)+1)
	c := map[string]any{"type": "certificates", "id": id, "links": map[string]string{"self": "https://" + appleHost + "/v1/certificates/" + id}, "attributes": map[string]any{
		"name": "Apple Distribution: Some Person", "displayName": "Some Person", "certificateType": kind, "serialNumber": "0CCC" + id, "platform": nil,
		"certificateContent": base64.StdEncoding.EncodeToString(content), "expirationDate": now.AddDate(0, 0, days).Format("2006-01-02T15:04:05.000-07:00"),
	}}
	a.certificates = append(a.certificates, c)
	a.shown = len(a.certificates)
	return c
}

func (a *apple) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, r)
	kept := httptest.NewRecorder()
	a.serve(kept, r)
	if kept.Header().Get("cut") != "" {
		panic(http.ErrAbortHandler)
	}
	for k, v := range kept.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(kept.Code)
	_, _ = w.Write(kept.Body.Bytes())
}

func (a *apple) serve(w *httptest.ResponseRecorder, r *http.Request) {
	if !a.knows(r) {
		problem(w, 401, "NOT_AUTHORIZED", "MARKER")
		return
	}
	instead := ""
	if next := a.answers[r.Method]; len(next) > 0 {
		a.answers[r.Method], instead = next[1:], next[0]
	}
	status, body, _ := strings.Cut(instead, " ")
	if code, err := strconv.Atoi(status); err == nil {
		if code/100 == 3 {
			w.Header().Set("Location", body)
		}
		w.WriteHeader(code)
		_, _ = w.WriteString(body)
		return
	}
	switch {
	case instead == gone:
	case r.Method+" "+r.URL.Path == "GET /v1/certificates":
		a.list(w, r)
	case r.Method+" "+r.URL.Path == "POST /v1/certificates":
		a.create(w, r)
	default:
		a.t.Errorf("Apple was asked: %s %s", r.Method, r.URL.Path)
		problem(w, 404, "NOT_FOUND", "MARKER")
	}
	switch instead {
	case lost:
		w.Code, w.Body = 500, bytes.NewBufferString("<html>outage")
	case cut, gone:
		w.Header().Set("cut", "yes")
	}
}

// knows checks the token. One for a read may be good for this read only, and one for the order has
// to be good for it: Apple knows limits for GET only.
func (a *apple) knows(r *http.Request) bool {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a.tokens = append(a.tokens, token)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	var head struct{ Alg, Kid, Typ string }
	var body struct {
		Iss, Aud string
		Iat, Exp int64
		Scope    []string
	}
	for i, into := range []any{&head, &body} {
		raw, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil || json.Unmarshal(raw, into) != nil {
			return false
		}
	}
	q := r.URL.Query()
	entry := "GET " + r.URL.Path + "?fields[certificates]=" + q.Get("fields[certificates]")
	if read := r.Method == http.MethodGet; read != slices.Contains(body.Scope, entry) || !read && body.Scope != nil {
		a.t.Errorf("a token for %q was sent with a %s", body.Scope, r.Method)
		return false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return err == nil && len(signature) == 64 &&
		ecdsa.Verify(&testKey.PublicKey, sum[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) &&
		head.Alg == "ES256" && head.Typ == "JWT" && head.Kid == testKeyID && body.Iss == testIssuer &&
		body.Aud == "appstoreconnect-v1" && body.Exp-body.Iat <= 20*60 && body.Exp > now.Unix() && body.Iat <= now.Unix()
}

func problem(w http.ResponseWriter, status int, code, detail string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"id": "f0e1", "status": strconv.Itoa(status), "code": code, "title": "MARKER", "detail": detail}}})
}

// list answers with one page, with the wanted fields.
func (a *apple) list(w http.ResponseWriter, r *http.Request) {
	q, found := r.URL.Query(), a.certificates
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit < 1 || limit > 200 {
		problem(w, 400, "PARAMETER_ERROR.INVALID", "MARKER")
		return
	}
	if a.made > 0 && a.hide > 0 {
		a.hide--
		found = found[:a.shown-1]
	}
	from, _ := strconv.Atoi(q.Get("cursor"))
	size := min(limit, a.page)
	to := min(from+size, len(found))
	data := []any{}
	for _, c := range found[from:to] {
		data = append(data, show(c, strings.Split(q.Get("fields[certificates]"), ",")))
	}
	links := map[string]any{"self": "https://" + appleHost + r.URL.RequestURI()}
	if to < len(found) {
		q.Set("cursor", strconv.Itoa(to))
		links["next"] = "https://" + appleHost + r.URL.Path + "?" + q.Encode()
	}
	paging := map[string]any{"limit": size, "total": len(found)}
	if a.total != nil {
		if paging["total"] = a.total(len(found)); paging["total"] == nil {
			delete(paging, "total")
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "links": links, "meta": map[string]any{"paging": paging}})
}

// show returns a certificate with only these attributes.
func show(c map[string]any, fields []string) map[string]any {
	attributes := map[string]any{}
	for name, value := range c["attributes"].(map[string]any) {
		if slices.Contains(fields, name) {
			attributes[name] = value
		}
	}
	return map[string]any{"type": c["type"], "id": c["id"], "links": c["links"], "attributes": attributes}
}

// create wants exactly what Apple's request for a certificate describes.
func (a *apple) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Data struct {
			Type       string
			Attributes struct{ CertificateType, CsrContent string }
		}
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	err := d.Decode(&in)
	block, _ := pem.Decode([]byte(in.Data.Attributes.CsrContent))
	if err != nil || in.Data.Type != "certificates" || in.Data.Attributes.CertificateType != distribution || r.Header.Get("Content-Type") != "application/json" || block == nil {
		a.t.Errorf("an order that Apple does not know: %v, %+v", err, in)
		problem(w, 422, "ENTITY_UNPROCESSABLE", "MARKER")
		return
	}
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		problem(w, 409, "ENTITY_ERROR.ATTRIBUTE.INVALID", "MARKER")
		return
	}
	there := 0
	for _, c := range a.certificates {
		if c["attributes"].(map[string]any)["certificateType"] == distribution {
			there++
		}
	}
	if there >= a.places {
		problem(w, 409, "ENTITY_ERROR", "You already have a current Distribution certificate or a pending certificate request.")
		return
	}
	made := a.add(distribution, certified(request.PublicKey, 365), 365)
	a.made++
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": made, "links": map[string]string{"self": "https://" + appleHost + r.URL.Path}})
}

// orders is how many orders have reached Apple.
func (a *apple) orders() int {
	n := 0
	for _, r := range a.requests {
		if r.Method != http.MethodGet {
			n++
		}
	}
	return n
}

// tripper is a way to Apple of one function.
type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// standIn takes the requests that passed the gate to the stand-in. There is no way to Apple.
func standIn(t *testing.T, server *httptest.Server) http.RoundTripper {
	return tripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != appleHost || r.URL.Scheme != "https" {
			return nil, fmt.Errorf("a test asked %s", r.URL.Host)
		}
		if r.Method != http.MethodGet && r.GetBody != nil {
			t.Error("Go's own client could send the order a second time")
		}
		r = r.Clone(r.Context())
		r.URL.Host = server.Listener.Addr().String()
		return server.Client().Transport.RoundTrip(r)
	})
}

// result is what a run of the whole program has left.
type result struct {
	code     int
	out, err string
	waits    []time.Duration
	files    map[string]string
}

func (r result) text() string { return r.out + r.err }

// has fails the test if a text is not in what the program said.
func (r result) has(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(r.text(), text) {
			t.Errorf("it does not say %q:\n%s", text, r.text())
		}
	}
}

// run starts the program for a request and looks after every run whether its log is harmless.
func (a *apple) run(t *testing.T, request string, args ...string) result {
	t.Helper()
	return a.runWith(t, t.Context(), func(next http.RoundTripper) http.RoundTripper { return next }, request, args...)
}

// runWith does so with something around the way to the stand-in, and until ctx ends.
func (a *apple) runWith(t *testing.T, ctx context.Context, wrap func(http.RoundTripper) http.RoundTripper, request string, args ...string) result {
	t.Helper()
	folder := t.TempDir()
	file, dir := filepath.Join(folder, "request.pem"), filepath.Join(folder, "new", "out")
	if err := os.WriteFile(file, []byte(request), 0o600); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, "--make") && !slices.Contains(args, "--sum") { // somebody has read it in the look
		if its, err := readRequest(file); err == nil {
			args = append(slices.Clone(args), "--sum", its.sum)
		}
	}
	server := httptest.NewUnstartedServer(a)
	server.EnableHTTP2 = true // as Apple's
	server.StartTLS()
	defer server.Close()
	env, res := testEnv(), result{}
	var out, errs bytes.Buffer
	p := &program{
		apple: wrap(standIn(t, server)), now: func() time.Time { return now }, getenv: func(n string) string { return env[n] }, out: &out, err: &errs,
		sleep: func(ctx context.Context, d time.Duration) error { res.waits = append(res.waits, d); return ctx.Err() },
	}
	before := a.orders()
	res.code = p.run(ctx, append([]string{"--request", file, "--out", dir}, args...))
	res.out, res.err, res.files = out.String(), errs.String(), files(t, dir)
	if n := a.orders() - before; n > 1 || n == 1 && !slices.Contains(args, "--make") {
		t.Errorf("%d orders were sent", n)
	}
	a.harmless(t, res)
	return res
}

func (a *apple) harmless(t *testing.T, r result) {
	t.Helper()
	secrets := []string{testKeyID, testIssuer, testEnv()[keyName][40:80], "-----BEGIN", "Some Person", "person@", "TEAM123456", "MARKER", "CERT0", "0CCC", "MII"}
	for _, token := range a.tokens {
		secrets = append(secrets, strings.Split(token, ".")...)
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(r.text(), s) {
			t.Errorf("the log holds %q:\n%s", s, r.text())
		}
	}
	for name, content := range r.files {
		if strings.Contains(content, testKeyID) || strings.Contains(content, "PRIVATE KEY") {
			t.Errorf("%s holds a key", name)
		}
	}
}

// files returns what is in dir, and wants every file to be for its owner alone.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return found
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", e.Name(), info.Mode(), err)
		}
		found[e.Name()] = string(must(os.ReadFile(filepath.Join(dir, e.Name()))))
	}
	return found
}

// isFor reports whether the file that a run has left is a certificate for this key.
func (r result) isFor(key *rsa.PrivateKey) bool {
	c, err := x509.ParseCertificate([]byte(r.files[certificateFile]))
	return err == nil && key.PublicKey.Equal(c.PublicKey)
}
