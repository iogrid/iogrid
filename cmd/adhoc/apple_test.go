package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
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
var now = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

// apple is a stand-in for Apple's API. It does what the documentation of the App Store Connect
// API says, and only for what this program asks; docs/how-to/sign-ad-hoc.md says what the
// documentation leaves open. Where answers of Apple that others have published are more exact, it
// follows them: recorded_test.go.
type apple struct {
	t      *testing.T
	public *ecdsa.PublicKey

	mu           sync.Mutex
	certificates []*thing
	devices      []*thing
	bundles      []*thing
	profiles     []*thing
	page         int                                                // the most entries in one page
	taken        map[string]bool                                    // identifiers of other teams
	byItself     []string                                           // what a new identifier has at once
	refuse       map[string][]string                                // "METHOD path": what to answer instead, once for each entry
	late         bool                                               // new profiles do not have the rights of the capabilities yet
	phones       func(identifier string, devices []string) []string // puts other ones into a profile that is made
	spoil        func(identifier, content string) string            // changes a profile that is made
	noScopes     bool                                               // it takes no token with a scope
	time         func() time.Time
	hide         int // so many lists do not show yet what was made last

	made     []string // "path name", in order
	requests []*http.Request
	answers  []string
	tokens   map[string]bool
}

type thing struct {
	id         string
	attributes map[string]any
	related    map[string][]string // the ids of others
	fresh      bool
}

// The errors that Apple's page on status codes and this repository's workflows show.
const (
	busy    = `500 <html>outage`
	limited = `429 {"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached.","detail":"We've received too many requests for this API."}]}`
	denied  = `403 {"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons","detail":"The API key in use does not allow this request"}]}`
	lost    = "lost" // it does what was asked and answers 500
	cut     = "cut"  // the same, and ends the connection
)

func newApple(t *testing.T) *apple {
	return &apple{t: t, public: &testKey.PublicKey, time: func() time.Time { return now }, page: 200, taken: map[string]bool{}, byItself: []string{"IN_APP_PURCHASE"},
		refuse: map[string][]string{}, tokens: map[string]bool{},
		certificates: []*thing{
			certificate("CERTDEV001", "DEVELOPMENT", "0AAA01", 300),
			certificate("CERTOTHER2", "DISTRIBUTION", "0BBB02", 300),
			certificate("CERTLIVE03", "DISTRIBUTION", "0CCC03", 199),
			certificate("CERTOLD004", "IOS_DISTRIBUTION", "0DDD04", -1),
		},
		devices: []*thing{
			device("DEVPHONE01", "Alba's iPhone", "IPHONE", "ENABLED", 1),
			device("DEVPHONE02", "Bruno's iPhone", "IPHONE", "ENABLED", 2),
			device("DEVPHONE03", "Cleo's old iPhone", "IPHONE", "DISABLED", 3),
			device("DEVPAD0004", "Dora's iPad", "IPAD", "ENABLED", 4),
			device("DEVTWIN005", "iPhone", "IPHONE", "ENABLED", 5),
			device("DEVTWIN006", "iPhone", "IPHONE", "ENABLED", 6),
		},
	}
}

func certificate(id, kind, serial string, days int) *thing {
	return &thing{id: id, attributes: map[string]any{
		"name": "Apple Distribution: Some Person", "displayName": "Some Person", "certificateType": kind, "serialNumber": serial,
		"certificateContent": "TUlJ", "expirationDate": now.AddDate(0, 0, days).Format("2006-01-02T15:04:05.000-07:00"),
	}}
}

// number is the UDID of the n-th device.
func number(n int) string { return fmt.Sprintf("00008110-%016X", 0xABCDEF000000+n) }

func device(id, name, class, status string, n int) *thing {
	return &thing{id: id, attributes: map[string]any{
		"name": name, "deviceClass": class, "status": status, "platform": "IOS", "udid": number(n), "model": "iPhone 15",
	}}
}

func (a *apple) addBundle(identifier string, has ...string) *thing {
	b := &thing{id: fmt.Sprintf("BUNDLE%04d", len(a.bundles)+1),
		attributes: map[string]any{"identifier": identifier, "name": "Some App", "platform": "UNIVERSAL", "seedId": "TEAM123456"}, // so it is shown, also if IOS was ordered
		related:    map[string][]string{"bundleIdCapabilities": append(slices.Clone(a.byItself), has...)}}
	a.bundles = append(a.bundles, b)
	return b
}

// signedProfile is a profile as Apple's note TN3125 shows it: a list as text, in a signature.
const signedProfile = `a signed profile %s with %s
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>AppIDName</key>
	<string>Some App</string>
	<key>ApplicationIdentifierPrefix</key>
	<array><string>TEAM123456</string></array>
	<key>DER-Encoded-Profile</key>
	<data>TUlJTg==</data>
	<key>Entitlements</key>
	<dict>
		<key>application-identifier</key>
		<string>TEAM123456.%s</string>
		<key>keychain-access-groups</key>
		<array><string>TEAM123456.*</string><string>com.apple.token</string></array>
		<key>get-task-allow</key>
		<false/>
		<key>com.apple.developer.team-identifier</key>
		<string>TEAM123456</string>
		%s
	</dict>
	<key>ExpirationDate</key>
	<date>%s</date>
	<key>ProvisionedDevices</key>
	<array>%s</array>
	<key>TimeToLive</key>
	<integer>199</integer>
</dict>
</plist>
and the end of the signature`

var rightsInProfile = map[string]string{
	"APPLE_ID_AUTH":      "<array><string>Default</string></array>",
	"APP_GROUPS":         "<array/>",
	"ASSOCIATED_DOMAINS": "<string>*</string>",
	"NETWORK_EXTENSIONS": "<array><string>app-proxy-provider</string><string>content-filter-provider</string><string>packet-tunnel-provider</string><string>dns-proxy</string></array>",
	"PUSH_NOTIFICATIONS": "<string>production</string>",
}

func (a *apple) addProfile(name, bundle, certificate string, devices ...string) *thing {
	id := fmt.Sprintf("PROFILE%03d", len(a.profiles)+1)
	of, rights := "", ""
	for _, b := range a.bundles {
		if b.id != bundle {
			continue
		}
		of = b.attributes["identifier"].(string)
		for _, c := range b.related["bundleIdCapabilities"] {
			if rightOf[c] != "" && !a.late {
				rights += "<key>" + rightOf[c] + "</key>" + rightsInProfile[c]
			}
		}
	}
	if a.phones != nil {
		devices = a.phones(of, devices)
	}
	numbers := ""
	for _, d := range a.devices {
		if slices.Contains(devices, d.id) {
			numbers += "<string>" + d.attributes["udid"].(string) + "</string>"
		}
	}
	content := fmt.Sprintf(signedProfile, id, number(1), of, rights, now.AddDate(0, 0, 199).Format(time.RFC3339), numbers)
	if a.spoil != nil {
		content = a.spoil(of, content)
	}
	p := &thing{id: id, attributes: map[string]any{
		"name": name, "platform": "IOS", "profileType": adHoc, "profileState": "ACTIVE", "uuid": "uuid-" + id,
		"profileContent": base64.StdEncoding.EncodeToString([]byte(content)),
		// The older of the two forms in which Apple writes a time.
		"expirationDate": now.AddDate(0, 0, 199).Format("2006-01-02T15:04:05.000-0700"),
	}, related: map[string][]string{"bundleId": {bundle}, "certificates": {certificate}, "devices": devices}}
	a.profiles = append(a.profiles, p)
	return p
}

func (a *apple) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, r)
	kept := httptest.NewRecorder()
	a.serve(kept, r)
	a.answers = append(a.answers, kept.Body.String())
	if kept.Code == 0 || kept.Header().Get("cut") != "" {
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
		problem(w, 401, "NOT_AUTHORIZED", "")
		return
	}
	// A list that belongs to one entry: its address with {id}, and the entry.
	path, of := strings.Split(r.URL.Path, "/"), ""
	if len(path) == 5 {
		path[3], of = "{id}", path[3]
	}
	what := r.Method + " " + strings.Join(path, "/")
	afterwards := ""
	if next := a.refuse[what]; len(next) > 0 {
		a.refuse[what] = next[1:]
		status, body, _ := strings.Cut(next[0], " ")
		if code, err := strconv.Atoi(status); err == nil {
			a.noScopes = a.noScopes || code == 401 || code == 403 // then the program asks once without
			if code/100 == 3 {
				w.Header().Set("Location", body)
			}
			w.WriteHeader(code)
			_, _ = w.WriteString(body)
			return
		}
		afterwards = next[0]
	}
	switch what {
	case "GET /v1/certificates":
		a.list(w, r, "certificates", a.certificates)
	case "GET /v1/devices":
		a.list(w, r, "devices", a.devices)
	case "GET /v1/bundleIds":
		a.list(w, r, "bundleIds", a.bundles)
	case "GET /v1/profiles":
		a.list(w, r, "profiles", a.profiles)
	case "GET /v1/bundleIds/{id}/bundleIdCapabilities":
		a.listOf(w, r, "bundleIdCapabilities", a.bundles, of)
	case "GET /v1/profiles/{id}/certificates", "GET /v1/profiles/{id}/devices":
		a.listOf(w, r, path[4], a.profiles, of)
	case "POST /v1/bundleIds", "POST /v1/bundleIdCapabilities", "POST /v1/profiles":
		a.create(w, r)
	default:
		a.t.Errorf("Apple was asked: %s", what)
		problem(w, 404, "NOT_FOUND", "")
	}
	switch afterwards {
	case lost:
		w.Code, w.Body = 500, bytes.NewBufferString("<html>outage")
	case cut:
		w.Header().Set("cut", "yes")
	}
}

// knows checks the token as "Generating Tokens for API Requests" describes it.
func (a *apple) knows(r *http.Request) bool {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a.tokens[token] = true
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
	if body.Scope != nil && (a.noScopes || !slices.ContainsFunc(body.Scope, func(s string) bool { return allows(s, r) })) {
		return false
	}
	if body.Scope == nil && r.Method == http.MethodGet && !a.noScopes {
		a.t.Errorf("a token that can do everything was sent to read %s", r.URL.Path)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return err == nil && len(signature) == 64 &&
		ecdsa.Verify(a.public, sum[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) &&
		head.Alg == "ES256" && head.Typ == "JWT" && head.Kid == testKeyID && body.Iss == testIssuer &&
		body.Aud == "appstoreconnect-v1" && body.Exp-body.Iat <= 20*60 && body.Exp > a.time().Unix() && body.Iat <= a.time().Unix()
}

// allows is the stricter way to read "Determine the Scope of the Token": GET only, and the
// query has to be the same but for limit, cursor and sort.
func allows(scope string, r *http.Request) bool {
	path, query, _ := strings.Cut(scope, "?")
	want := r.URL.Query()
	for _, k := range []string{"limit", "cursor", "sort"} {
		want.Del(k)
	}
	for _, entry := range strings.Split(query, "&") {
		k, v, _ := strings.Cut(entry, "=")
		if query != "" && want.Get(k) != v {
			return false
		}
		want.Del(k)
	}
	return r.Method == http.MethodGet && path == "GET "+r.URL.Path && len(want) == 0
}

func problem(w http.ResponseWriter, status int, code, pointer string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{
		"id": "f0e1", "status": strconv.Itoa(status), "code": code, "title": "Something is wrong",
		"detail": "It is about Alba's iPhone with the number " + number(1), "source": map[string]string{"pointer": pointer},
	}}})
}

// noLimit is what Apple writes where it knows no limit.
const noLimit = 1<<31 - 1

// listOf answers with what belongs to one entry of all.
func (a *apple) listOf(w http.ResponseWriter, r *http.Request, kind string, all []*thing, id string) {
	at := slices.IndexFunc(all, func(t *thing) bool { return t.id == id })
	if at < 0 {
		problem(w, 404, "NOT_FOUND", "")
		return
	}
	var its []*thing
	for _, one := range all[at].related[kind] {
		if kind == "bundleIdCapabilities" {
			its = append(its, &thing{id: id + "_" + one, attributes: map[string]any{"capabilityType": one, "settings": nil}, related: map[string][]string{"bundleId": {id}}})
			continue
		}
		for _, t := range append(slices.Clone(a.certificates), a.devices...) {
			if t.id == one {
				its = append(its, t)
			}
		}
	}
	a.list(w, r, kind, its)
}

// list answers with one page, with the wanted fields, and with what include asks for.
func (a *apple) list(w http.ResponseWriter, r *http.Request, kind string, all []*thing) {
	q, size := r.URL.Query(), a.page
	if limit, err := strconv.Atoi(q.Get("limit")); kind == "bundleIdCapabilities" {
		if size = noLimit; q.Has("limit") {
			problem(w, 400, "PARAMETER_ERROR.ILLEGAL", "")
			return
		}
	} else if size = min(size, limit); err != nil || limit < 1 || limit > 200 {
		problem(w, 400, "PARAMETER_ERROR.INVALID", "")
		return
	}
	var found []*thing
	for _, t := range all {
		id, identifier := q.Get("filter[id]"), q.Get("filter[identifier]")
		name, _ := t.attributes["identifier"].(string)
		// Longer identifiers are found, too: this program must not rely on the filter.
		if (id == "" || t.id == id) && strings.HasPrefix(name, identifier) && (!t.fresh || a.hide < 1) {
			found = append(found, t)
		}
	}
	a.hide--
	total := len(found)
	from, _ := strconv.Atoi(q.Get("cursor"))
	found = found[min(from, total):min(from+size, total)]

	self := "https://" + appleHost + r.URL.Path
	links := map[string]string{"self": self}
	if from+size < total {
		q.Set("cursor", strconv.Itoa(from+size))
		links["next"] = self + "?" + q.Encode()
	}
	data, included := []any{}, []any{}
	for _, t := range found {
		data = append(data, a.show(q, kind, t, &included))
	}
	w.Header().Set("X-Rate-Limit", "user-hour-lim:3500;user-hour-rem:3400;")
	page := map[string]any{"data": data, "links": links, "meta": map[string]any{"paging": map[string]any{"total": total, "limit": size}}}
	if len(included) > 0 {
		page["included"] = included
	}
	_ = json.NewEncoder(w).Encode(page)
}

func (a *apple) show(q url.Values, kind string, t *thing, included *[]any) map[string]any {
	wanted := func(field string) bool {
		fields := q.Get("fields[" + kind + "]")
		return fields == "" || slices.Contains(strings.Split(fields, ","), field)
	}
	attributes, relationships := map[string]any{}, map[string]any{}
	for k, v := range t.attributes {
		if wanted(k) {
			attributes[k] = v
		}
	}
	for name, ids := range t.related {
		if !wanted(name) {
			continue
		}
		one := map[string]any{"links": map[string]string{"self": "https://" + appleHost + "/v1/x"}}
		relationships[name] = one
		most, err := strconv.Atoi(q.Get("limit[" + name + "]"))
		if err != nil {
			most = noLimit
		}
		of := name
		if name == "bundleId" {
			of = "bundleIds"
		} else {
			one["meta"] = map[string]any{"paging": map[string]any{"total": 0, "limit": most}} // 0, however many there are
		}
		if !slices.Contains(strings.Split(q.Get("include"), ","), name) {
			continue // then Apple gives only this and links
		}
		data := []any{}
		for _, id := range ids[:min(len(ids), most)] {
			entry := map[string]any{"type": of, "id": id}
			if name == "bundleIdCapabilities" {
				entry["id"] = t.id + "_" + id
				*included = append(*included, map[string]any{"type": of, "id": t.id + "_" + id, "attributes": map[string]any{"capabilityType": id}})
			} else if at := slices.IndexFunc(a.devices, func(d *thing) bool { return d.id == id }); at >= 0 {
				*included = append(*included, a.show(q, of, a.devices[at], included))
			}
			data = append(data, entry)
		}
		if one["data"] = data; name == "bundleId" {
			one["data"] = data[0]
		}
	}
	return map[string]any{"type": kind, "id": t.id, "attributes": attributes, "relationships": relationships}
}

type link struct{ Type, ID string }

// create wants exactly what Apple's three create requests describe.
func (a *apple) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Data struct {
			Type          string
			Attributes    struct{ Identifier, Name, Platform, CapabilityType, ProfileType string }
			Relationships struct {
				BundleID     struct{ Data link } `json:"bundleId"`
				Certificates struct{ Data []link }
				Devices      struct{ Data []link }
			}
		}
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	kind := strings.TrimPrefix(r.URL.Path, "/v1/")
	if err := d.Decode(&in); err != nil || in.Data.Type != kind || r.Header.Get("Content-Type") != "application/json" {
		problem(w, 422, "ENTITY_UNPROCESSABLE", "")
		return
	}
	at, to := in.Data.Attributes, in.Data.Relationships
	has := func(all []*thing, l link, kind string) *thing {
		i := slices.IndexFunc(all, func(t *thing) bool { return l.Type == kind && t.id == l.ID })
		if i < 0 {
			return nil
		}
		return all[i]
	}
	var made *thing
	name := ""
	switch kind {
	case "bundleIds":
		name = at.Identifier
		exists := slices.ContainsFunc(a.bundles, func(t *thing) bool { return t.attributes["identifier"] == name })
		switch {
		case at.Platform != "IOS": // the forum: UNIVERSAL is shown, but not taken
			problem(w, 409, "ENTITY_ERROR.ATTRIBUTE.TYPE", "/data/attributes/platform")
			return
		case strings.Contains(at.Name, "Forbidden"):
			problem(w, 409, "ENTITY_ERROR.ATTRIBUTE.INVALID", "/data/attributes/name")
			return
		case a.taken[name] || exists:
			problem(w, 409, "ENTITY_ERROR.ATTRIBUTE.INVALID", "/data/attributes/identifier")
			return
		}
		made = a.addBundle(name)
		made.attributes["name"] = at.Name
	case "bundleIdCapabilities":
		bundle := has(a.bundles, to.BundleID.Data, "bundleIds")
		name = at.CapabilityType
		if _, known := capabilities[name]; bundle == nil || !known || slices.Contains(bundle.related[kind], name) {
			problem(w, 409, "ENTITY_ERROR", "/data/attributes/capabilityType")
			return
		}
		bundle.related[kind] = append(bundle.related[kind], name)
		made = &thing{id: bundle.id + "_" + name, attributes: map[string]any{"capabilityType": name}}
		for _, p := range a.profiles { // "Provisioning profiles that contain a modified App ID become invalid."
			if p.related["bundleId"][0] == bundle.id {
				p.attributes["profileState"] = "INVALID"
			}
		}
	case "profiles":
		name = at.Name
		ok := at.ProfileType == adHoc && has(a.bundles, to.BundleID.Data, "bundleIds") != nil && len(to.Certificates.Data) == 1 &&
			has(a.certificates, to.Certificates.Data[0], "certificates") != nil && len(to.Devices.Data) > 0 &&
			!slices.ContainsFunc(a.profiles, func(t *thing) bool { return t.attributes["name"] == name })
		var devices []string
		for _, l := range to.Devices.Data {
			ok = ok && has(a.devices, l, "devices") != nil
			devices = append(devices, l.ID)
		}
		if !ok {
			problem(w, 409, "ENTITY_ERROR", "")
			return
		}
		slices.Reverse(devices) // the order says nothing
		made = a.addProfile(name, to.BundleID.Data.ID, to.Certificates.Data[0].ID, devices...)
	}
	made.fresh = true
	a.made = append(a.made, kind+" "+name)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": a.show(url.Values{"include": {"bundleId,bundleIdCapabilities,certificates,devices"}}, kind, made, new([]any)), "links": map[string]string{}})
}

// standIn takes the requests that passed the gate to the stand-in. There is no way to Apple.
type standIn struct{ server *httptest.Server }

func (s standIn) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != appleHost || r.URL.Scheme != "https" {
		return nil, fmt.Errorf("a test asked %s", r.URL.Host)
	}
	r = r.Clone(r.Context())
	r.URL.Host = s.server.Listener.Addr().String()
	return s.server.Client().Transport.RoundTrip(r)
}

const (
	testKeyID  = "KEYIDSECRET"
	testIssuer = "issuer-0000-secret"
)

var testKey = func() *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return key
}()

// p8 is the key as Apple gives it.
func p8(key any) string {
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))
}

func testEnv() map[string]string {
	return map[string]string{issuerName: testIssuer, keyIDName: testKeyID, keyName: base64.StdEncoding.EncodeToString([]byte(p8(testKey)))}
}

// result is what a run of the whole program has left.
type result struct {
	code     int
	out, err string
	waits    []time.Duration
	dir      string // of --out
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

// run starts the program with a plan and looks after every run whether its log is harmless.
func (a *apple) run(t *testing.T, plan any, dir string, args ...string) result {
	t.Helper()
	return runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper { return next }, plan, dir, args...)
}

// runWith does so with something around the way to the stand-in, and until ctx ends.
func runWith(t *testing.T, a *apple, ctx context.Context, wrap func(http.RoundTripper) http.RoundTripper, plan any, dir string, args ...string) result {
	t.Helper()
	raw, ok := plan.(string)
	if !ok {
		b, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(a)
	defer server.Close()
	env, res := testEnv(), result{dir: dir}
	var out, errs bytes.Buffer
	p := &program{
		apple: wrap(standIn{server}), now: func() time.Time { return now }, getenv: func(n string) string { return env[n] }, out: &out, err: &errs,
		sleep: func(ctx context.Context, d time.Duration) error { res.waits = append(res.waits, d); return ctx.Err() },
	}
	if args = append([]string{"profiles", "--plan", file}, args...); plan == noPlan {
		args = []string{"iphones"}
	}
	if dir != "" {
		args = append(args, "--out", dir)
	}
	res.code = p.run(ctx, args)
	res.out, res.err = out.String(), errs.String()
	a.harmless(t, res)
	return res
}

func (a *apple) harmless(t *testing.T, r result) {
	t.Helper()
	secrets := []string{testKeyID, testIssuer, testEnv()[keyName][40:80], "BEGIN", "Some Person", "a signed profile", "TEAM123456", "uuid-"}
	for _, line := range strings.Split(p8(testKey), "\n") {
		if len(line) > 20 {
			secrets = append(secrets, line)
		}
	}
	for token := range a.tokens {
		if token != "" {
			secrets = append(secrets, token, strings.Split(token, ".")[2])
		}
	}
	for _, d := range a.devices {
		secrets = append(secrets, d.id, d.attributes["udid"].(string))
		if name := d.attributes["name"].(string); name != "iPhone" {
			secrets = append(secrets, name)
		}
	}
	for _, c := range a.certificates {
		secrets = append(secrets, c.id, c.attributes["serialNumber"].(string))
	}
	for _, p := range a.profiles {
		secrets = append(secrets, p.attributes["profileContent"].(string))
	}
	for _, s := range secrets {
		if strings.Contains(r.text(), s) {
			t.Errorf("the log holds %q:\n%s", s, r.text())
		}
	}
	// The numbers of the devices never even reach this program, but inside of a profile. What
	// Apple says about a mistake is the exception: it goes into a file.
	for _, answer := range a.answers {
		if strings.Contains(answer, number(1)) && !strings.Contains(answer, `"errors"`) {
			t.Error("Apple was asked for the numbers of the devices")
		}
	}
	for _, r := range a.requests {
		if makes, known := allowed[r.Method+" "+route(r.URL.Path)]; !known || !makes && r.Method != http.MethodGet {
			t.Errorf("Apple was asked: %s %s", r.Method, r.URL.Path)
		}
	}
}

// noPlan is for the list of the registered iPhones.
const noPlan = "adhoc iphones"

// aPlan has an app with an extension, on two phones.
func aPlan() *plan {
	p := &plan{Devices: []string{"Bruno's iPhone", "Alba's iPhone"}, Apps: []app{
		{Identifier: "org.example.app", Name: "Example App", Capabilities: []string{"NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS"}, Profile: "Example App ad hoc"},
		{Identifier: "org.example.app.tunnel", Name: "Example App Tunnel", Capabilities: []string{"NETWORK_EXTENSIONS"}, Profile: "Example Tunnel ad hoc"},
	}}
	p.Certificate.ID = "CERTLIVE03"
	return p
}

// everything of aPlan, in the order in which it is made.
var everything = []string{
	"bundleIds org.example.app", "bundleIdCapabilities NETWORK_EXTENSIONS", "bundleIdCapabilities PUSH_NOTIFICATIONS", "profiles Example App ad hoc",
	"bundleIds org.example.app.tunnel", "bundleIdCapabilities NETWORK_EXTENSIONS", "profiles Example Tunnel ad hoc",
}

func (a *apple) wantMade(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(a.made, want) {
		t.Errorf("made:\n%s\nwanted:\n%s", strings.Join(a.made, "\n"), strings.Join(want, "\n"))
	}
}

// files returns what is in dir, and wants every file to be for its owner alone.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != 0o600 {
			t.Errorf("%s has the mode %v", e.Name(), info.Mode())
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		found[e.Name()] = string(raw)
	}
	return found
}
