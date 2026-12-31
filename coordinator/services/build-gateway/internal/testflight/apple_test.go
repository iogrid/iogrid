package testflight

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5" //nolint:gosec // it is what Apple compares
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

const (
	anID     = "ABCDE12345"
	anIssuer = "57246542-96fe-1a63-e053-0824d011072a"
	partSize = 1000
)

// newP8 makes a key as Apple hands it out.
func newP8(t *testing.T) (text string, public *ecdsa.PublicKey) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})), &private.PublicKey
}

// atApple is one upload in the stand-in.
type atApple struct {
	app, version, build, state string
	errors                     []remark
	size                       int64
	parts                      map[int][]byte
	stands                     string // of the build, for testers
	gone                       bool   // this account has it no more
	cutInto                    int64  // how large a part is
}

// standIn answers like the App Store Connect API, as far as its documentation says it.
type standIn struct {
	*testing.T
	srv *httptest.Server
	now func() time.Time

	mu      sync.Mutex
	keys    map[string]*ecdsa.PublicKey // by ID
	issuer  string                      // of the team key; empty for an individual one
	apps    map[string]string           // identifier to Apple's ID
	uploads []*atApple                  // Apple's IDs are "up-0", "file-0", "build-0"
	// first gets each request before it is answered. A status is the answer then, with body; cut means none at all.
	first func(r *http.Request) (status int, body string)
	// after is called when a change has been made, before it is answered.
	after func(r *http.Request) (status int)
	count map[string]int // of each call, IDs left out
}

const cut = -1

func newStandIn(t *testing.T) *standIn {
	a := &standIn{T: t, now: time.Now, keys: map[string]*ecdsa.PublicKey{}, issuer: anIssuer, apps: map[string]string{"org.example.Demo": "4711", "org.example.Demo.More": "4712"}, count: map[string]int{}}
	a.srv = httptest.NewTLSServer(a)
	t.Cleanup(a.srv.Close)
	return a
}

func (a *standIn) client() *appleAPI {
	return &appleAPI{base: a.srv.URL, api: a.srv.Client(), parts: a.srv.Client(), now: func() time.Time { return a.now() }}
}

func (a *standIn) counted(call string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count[call]
}

// set changes an upload as if Apple had gone on with it.
func (a *standIn) set(n int, change func(*atApple)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change(a.uploads[n])
}

const hidden = "sig=the-signature-of-an-address"

func (a *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	call := r.Method
	for _, p := range path {
		if strings.ContainsAny(p, "0123456789") && p != "v1" {
			p = "*"
		}
		call += "/" + p
	}
	a.count[call]++
	give := func(status int, body string) {
		if status == cut {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	if a.first != nil {
		if status, body := a.first(r); status != 0 {
			give(status, body)
			return
		}
	}
	if path[0] == "part" {
		a.part(w, r, path[1], path[2], give)
		return
	}
	if !a.known(r.Header.Get("Authorization")) {
		give(http.StatusUnauthorized, refusalOf("NOT_AUTHORIZED", "Authentication credentials are missing or invalid."))
		return
	}
	status, body := a.answer(r, path)
	if a.after != nil && r.Method != http.MethodGet && status < 300 {
		if instead := a.after(r); instead != 0 {
			give(instead, "")
			return
		}
	}
	raw, err := json.Marshal(body)
	if text, ok := body.(string); ok {
		raw = []byte(text)
	}
	if err != nil {
		a.Error(err)
	}
	give(status, string(raw))
}

func refusalOf(code, detail string) string {
	return fmt.Sprintf(`{"errors":[{"id":"1","status":"4xx","code":%q,"title":"It is not possible.","detail":%q}]}`, code, detail)
}

// known checks a token as Apple does.
func (a *standIn) known(header string) bool {
	parts := strings.Split(strings.TrimPrefix(header, "Bearer "), ".")
	if len(parts) != 3 {
		return false
	}
	var head struct{ Alg, Kid, Typ string }
	var claims struct {
		Iss, Sub, Aud string
		Iat, Exp      int64
	}
	for i, into := range []any{&head, &claims} {
		raw, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil || json.Unmarshal(raw, into) != nil {
			return false
		}
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	public := a.keys[head.Kid]
	if err != nil || len(signature) != 64 || public == nil || head.Alg != "ES256" || head.Typ != "JWT" {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	now := a.now().Unix()
	who := claims.Iss == a.issuer && claims.Sub == ""
	if a.issuer == "" {
		who = claims.Iss == "" && claims.Sub == "user"
	}
	return ecdsa.Verify(public, sum[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) &&
		who && claims.Aud == "appstoreconnect-v1" && claims.Iat <= now && claims.Exp > now && claims.Exp-claims.Iat <= 20*60
}

func (a *standIn) part(w http.ResponseWriter, r *http.Request, upload, number string, give func(int, string)) {
	n, _ := strconv.Atoi(upload)
	i, _ := strconv.Atoi(number)
	raw, err := io.ReadAll(r.Body)
	switch {
	case err != nil:
		return
	case r.Header.Get("Authorization") != "":
		a.Error("the token went to the address of a part")
	case r.Method != http.MethodPut || r.URL.RawQuery != hidden || r.Header.Get("X-Of-Apple") != "as it says":
		give(http.StatusForbidden, "")
		return
	}
	a.uploads[n].parts[i] = raw
	w.Header().Set("ETag", number)
	give(http.StatusOK, "")
}

func (a *standIn) operations(n int) (all []map[string]any) {
	for at, i := int64(0), 0; at < a.uploads[n].size; at, i = at+a.uploads[n].cutInto, i+1 {
		all = append(all, map[string]any{"method": "PUT", "url": fmt.Sprintf("%s/part/%d/%d?%s", a.srv.URL, n, i, hidden), "offset": at,
			"length": min(a.uploads[n].cutInto, a.uploads[n].size-at), "requestHeaders": []map[string]string{{"name": "X-Of-Apple", "value": "as it says"}}})
	}
	return all
}

func (a *standIn) upload(n int) map[string]any {
	u := a.uploads[n]
	about := map[string]any{"type": "buildUploads", "id": "up-" + strconv.Itoa(n), "attributes": map[string]any{
		"cfBundleShortVersionString": u.version, "cfBundleVersion": u.build, "platform": "IOS",
		"state": map[string]any{"state": u.state, "errors": u.errors, "warnings": []any{}, "infos": []any{}}}}
	if u.state == complete {
		about["relationships"] = map[string]any{"build": map[string]any{"data": map[string]string{"type": "builds", "id": "build-" + strconv.Itoa(n)}}}
	}
	return about
}

func (a *standIn) answer(r *http.Request, path []string) (int, any) {
	number := func(of string) int {
		n, err := strconv.Atoi(of[strings.LastIndex(of, "-")+1:])
		if err != nil || n >= len(a.uploads) {
			return -1
		}
		return n
	}
	none := refusalOf("NOT_FOUND", "There is no resource with this id.")
	var asked struct {
		Data struct {
			Type, ID   string
			Attributes struct {
				Version, Build, Platform   string
				CfBundleShortVersionString string
				CfBundleVersion            string
				AssetType, FileName, Uti   string
				FileSize                   int64
				Uploaded                   bool
				SourceFileChecksums        struct {
					File struct{ Hash, Algorithm string }
				}
			}
			Relationships struct{ App, BuildUpload struct{ Data link } }
		}
	}
	if r.Method != http.MethodGet {
		if err := json.NewDecoder(r.Body).Decode(&asked); err != nil {
			return http.StatusBadRequest, refusalOf("ENTITY_INVALID", "The request entity is no JSON.")
		}
	}
	about := asked.Data.Attributes
	switch what := r.Method + " " + path[1]; {
	case what == "GET apps" && len(path) == 2:
		found := []any{}
		for bundle, id := range a.apps { // like Apple's, the filter also finds longer ones
			if strings.HasPrefix(bundle, r.URL.Query().Get("filter[bundleId]")) {
				found = append(found, map[string]any{"type": "apps", "id": id, "attributes": map[string]string{"bundleId": bundle}})
			}
		}
		return http.StatusOK, map[string]any{"data": found}
	case what == "GET apps" && len(path) == 4 && path[3] == "buildUploads":
		found := []any{}
		for n, u := range a.uploads {
			if u.app == path[2] && !u.gone {
				found = append(found, a.upload(n))
			}
		}
		return http.StatusOK, map[string]any{"data": found}
	case what == "POST buildUploads":
		if asked.Data.Type != "buildUploads" || about.Platform != "IOS" || about.CfBundleVersion == "" || about.CfBundleShortVersionString == "" || asked.Data.Relationships.App.Data.Type != "apps" {
			return http.StatusConflict, refusalOf("ENTITY_ERROR.ATTRIBUTE.REQUIRED", "Something is missing.")
		}
		a.uploads = append(a.uploads, &atApple{app: asked.Data.Relationships.App.Data.ID, version: about.CfBundleShortVersionString, build: about.CfBundleVersion,
			state: awaiting, parts: map[int][]byte{}, stands: "PROCESSING", cutInto: partSize})
		return http.StatusCreated, map[string]any{"data": a.upload(len(a.uploads) - 1)}
	case what == "POST buildUploadFiles":
		n := number(asked.Data.Relationships.BuildUpload.Data.ID)
		if n < 0 || about.AssetType != "ASSET" || about.Uti != "com.apple.ipa" || about.FileSize <= 0 || about.FileName == "" {
			return http.StatusConflict, refusalOf("ENTITY_ERROR.ATTRIBUTE.INVALID", "Something is wrong.")
		}
		a.uploads[n].size = about.FileSize
		return http.StatusCreated, map[string]any{"data": map[string]any{"type": "buildUploadFiles", "id": "file-" + strconv.Itoa(n), "attributes": map[string]any{"uploadOperations": a.operations(n)}}}
	}
	n := number(path[2])
	if n < 0 || a.uploads[n].gone {
		return http.StatusNotFound, none
	}
	u := a.uploads[n]
	switch r.Method + " " + path[1] {
	case "GET buildUploads":
		return http.StatusOK, map[string]any{"data": a.upload(n)}
	case "GET buildUploadFiles":
		return http.StatusOK, map[string]any{"data": map[string]any{"type": "buildUploadFiles", "id": path[2], "attributes": map[string]any{"uploadOperations": a.operations(n)}}}
	case "GET builds":
		return http.StatusOK, map[string]any{"data": map[string]any{"type": "buildBetaDetails", "id": path[2], "attributes": map[string]string{"internalBuildState": u.stands}}}
	case "PATCH buildUploadFiles":
		if u.state != awaiting {
			return http.StatusConflict, refusalOf("STATE_ERROR", "The file has been uploaded already.")
		}
		sum := md5.Sum(a.content(n)) //nolint:gosec // as above
		if given := about.SourceFileChecksums.File; !about.Uploaded || given.Algorithm != "MD5" || given.Hash != hex.EncodeToString(sum[:]) || int64(len(a.content(n))) != u.size {
			return http.StatusConflict, refusalOf("ENTITY_ERROR.ATTRIBUTE.INVALID", "The sum of the file is another one.")
		}
		u.state = processing
		return http.StatusOK, map[string]any{"data": map[string]any{"type": "buildUploadFiles", "id": path[2]}}
	}
	return http.StatusNotFound, none
}

// content is what has arrived of an upload.
func (a *standIn) content(n int) (all []byte) {
	for i := range len(a.uploads[n].parts) {
		all = append(all, a.uploads[n].parts[i]...)
	}
	return all
}

func (a *standIn) key(t *testing.T, id, issuer string) *Key {
	t.Helper()
	text, public := newP8(t)
	k, err := NewKey(id, issuer, text)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.keys[id] = public
	return k
}

func TestTheTokenIsOneThatAppleTakes(t *testing.T) {
	for kind, issuer := range map[string]string{"team": anIssuer, "individual": ""} {
		a := newStandIn(t)
		a.issuer = issuer
		k := a.key(t, anID, strings.ToUpper(issuer))
		if err := a.client().check(t.Context(), k); err != nil || k.Kind() != kind {
			t.Errorf("%s key: %v, %s", kind, err, k.Kind())
		}
		// Another key with the same name is none.
		_, a.keys[anID] = newP8(t)
		if no, ok := errors.AsType[*refused](a.client().check(t.Context(), k)); !ok || no.status != http.StatusUnauthorized || !no.has("NOT_AUTHORIZED") {
			t.Errorf("%s key of somebody else: %v", kind, no)
		}
	}
}

func TestOnlyWhatIsOnTheListGoesToApple(t *testing.T) {
	a := newStandIn(t)
	k := a.key(t, anID, anIssuer)
	for _, c := range []string{"DELETE /v1/buildUploads/up-1", "GET /v1/users", "POST /v1/betaTesters", "GET /v1/apps/1/betaGroups", "PATCH /v1/builds/1",
		"GET /v1/buildUploads/../users", "GET /v1/buildUploads/up-1/../../users", "GET /v1/buildUploads/up-1?x=y"} {
		method, path, _ := strings.Cut(c, " ")
		if err := a.client().do(t.Context(), k, method, path, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "not on the list") {
			t.Errorf("%s: %v", c, err)
		}
	}
	if len(a.count) != 0 {
		t.Errorf("Apple was asked: %v", a.count)
	}
}

func TestNoErrorSaysWhatIsSecret(t *testing.T) {
	a := newStandIn(t)
	k := a.key(t, anID, anIssuer)
	c := a.client()
	token, err := k.token(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p := part{Method: http.MethodPut, URL: a.srv.URL + "/part/0/0?" + hidden, Length: 1}
	var all []error
	for _, status := range []int{cut, http.StatusBadGateway, http.StatusTooManyRequests, http.StatusForbidden, http.StatusFound} {
		a.first = func(*http.Request) (int, string) { return status, refusalOf("FORBIDDEN_ERROR", "No.") }
		all = append(all, c.check(t.Context(), k), c.put(t.Context(), p, strings.NewReader("x")))
	}
	p.URL = "https://\x7f/?" + hidden
	all = append(all, c.put(t.Context(), p, strings.NewReader("x")))
	for i, err := range all {
		if err == nil || strings.Contains(err.Error(), hidden) || strings.Contains(err.Error(), token[:20]) || strings.Contains(err.Error(), a.srv.URL) {
			t.Errorf("%d: %v", i, err)
		}
	}
}

func TestAnAddressInsideIsNotCalled(t *testing.T) {
	a := newStandIn(t) // it listens on this computer, as our own services do in their network
	real := newApple(publicnet.Control)
	real.now = time.Now
	for _, c := range []*http.Client{real.api, real.parts} {
		c.Transport.(*http.Transport).TLSClientConfig = a.srv.Client().Transport.(*http.Transport).TLSClientConfig
	}
	real.base = a.srv.URL
	if err := real.check(t.Context(), a.key(t, anID, anIssuer)); !errors.Is(err, errAway) {
		t.Errorf("the API: %v", err)
	}
	if err := real.put(t.Context(), part{Method: http.MethodPut, URL: a.srv.URL + "/part/0/0?" + hidden, Length: 1}, strings.NewReader("x")); !errors.Is(err, errAway) {
		t.Errorf("a part: %v", err)
	}
	if len(a.count) != 0 {
		t.Errorf("it was called: %v", a.count)
	}
}

func TestPartsHaveToMakeUpTheFile(t *testing.T) {
	p := func(at, length int64) part { return part{URL: "https://a.example/x", Offset: at, Length: length} }
	for name, c := range map[string]struct {
		parts []part
		want  bool
	}{
		"both":              {[]part{p(0, 6), p(6, 4)}, true},
		"none":              {nil, false},
		"a hole":            {[]part{p(0, 5), p(6, 4)}, false},
		"twice":             {[]part{p(0, 6), p(5, 5)}, false},
		"too short":         {[]part{p(0, 9)}, false},
		"too long":          {[]part{p(0, 11)}, false},
		"a huge one":        {[]part{p(0, 6), p(6, 1<<63-1)}, false},
		"an empty one":      {[]part{p(0, 10), p(10, 0)}, false},
		"not over TLS":      {[]part{{URL: "http://a.example/x", Length: 10}}, false},
		"no address at all": {[]part{{URL: "https:x", Length: 10}}, false},
	} {
		if got := covers(c.parts, 10); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
