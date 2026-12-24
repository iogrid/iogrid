package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// carried counts what passes the gate.
type carried struct{ requests []string }

func (c *carried) RoundTrip(r *http.Request) (*http.Response, error) {
	c.requests = append(c.requests, r.Method+" "+r.URL.String())
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

func testClient(t *testing.T, to carrier, mayMake bool) *client {
	t.Helper()
	env := testEnv()
	key, err := readKey(func(n string) string { return env[n] })
	if err != nil {
		t.Fatal(err)
	}
	return newClient(&program{apple: to, now: func() time.Time { return now }, sleep: func(context.Context, time.Duration) error { return nil }},
		key, mayMake, func(string) {})
}

func TestGateIsTheListAndNothingElse(t *testing.T) {
	// Written out a second time, so that a change of the list has to be made twice.
	want := map[string]bool{
		"GET /v1/certificates": false, "GET /v1/devices": false, "GET /v1/bundleIds": false, "GET /v1/profiles": false,
		"GET /v1/bundleIds/{id}/bundleIdCapabilities": false, "GET /v1/profiles/{id}/certificates": false, "GET /v1/profiles/{id}/devices": false,
		"POST /v1/bundleIds": true, "POST /v1/bundleIdCapabilities": true, "POST /v1/profiles": true,
	}
	if !maps.Equal(allowed, want) {
		t.Fatalf("the list is %v", allowed)
	}
	methods := []string{"GET", "POST", "DELETE", "PATCH", "PUT", "HEAD", "OPTIONS", "CONNECT", "TRACE", "get", "post", "delete", "QUERY", ""}
	paths := []string{
		"/v1/certificates", "/v1/certificates/CERTLIVE03", "/v1/devices", "/v1/devices/DEVPHONE01",
		"/v1/bundleIds", "/v1/bundleIds/B1", "/v1/bundleIds/B1/bundleIdCapabilities", "/v1/bundleIds/B1/profiles",
		"/v1/bundleIdCapabilities", "/v1/bundleIdCapabilities/C1", "/v1/profiles", "/v1/profiles/P1", "/v1/profiles/P1/certificates",
		"/v1/users", "/v1/apps", "/v1/builds", "/v1/betaTesters/T1", "/v2/certificates", "/v1/passTypeIds", "/v1/merchantIds",
		"", "/", "/v1", "/v1/", "/v1/certificates/", "//v1/certificates", "/v1//certificates", "/v1/profiles/../certificates",
		"/v1/bundleIds/../certificates/CERTLIVE03", "/v1/Certificates", "/V1/certificates", "/v1/certificates?x", "/v1/certificates%2FCERTLIVE03",
		"/v1/profiles/P1/devices", "/v1/profiles/P1/bundleId", "/v1/profiles/P1/relationships/devices", "/v1/profiles/{id}/devices", "/v1/profiles//devices",
		"/v1/profiles/../devices", "/v1/profiles/P1/devices/", "/v1/profiles/P1/devices\n", "/v1/profiles/P 1/devices", "/v1/profiles/P1/x/devices", "/v1/profiles/P1?a=/devices",
		"/v1/devices/P1/certificates", "/v1/certificates/P1/devices", "/v1/bundleIds/P1/devices", "/v2/profiles/P1/devices", "/x/v1/profiles/P1/devices",
		"/v1/profiles/" + strings.Repeat("P", 65) + "/devices",
	}
	ofOne := map[string]string{"/v1/bundleIds/B1/bundleIdCapabilities": "/v1/bundleIds/{id}/bundleIdCapabilities",
		"/v1/profiles/P1/certificates": "/v1/profiles/{id}/certificates", "/v1/profiles/P1/devices": "/v1/profiles/{id}/devices"}
	for _, mayMake := range []bool{false, true} {
		passed := &carried{}
		c := testClient(t, passed, mayMake)
		tried := 0
		for _, method := range methods {
			for _, path := range paths {
				makes, known := want[method+" "+path]
				if with, one := ofOne[path]; one {
					makes, known = want[method+" "+with]
				} else if strings.Contains(path, "{") {
					known = false
				}
				before := len(passed.requests)
				_, err := c.http.Do(&http.Request{Method: method, Host: appleHost, URL: &url.URL{Scheme: "https", Host: appleHost, Path: path}, Header: http.Header{}})
				went := len(passed.requests) > before
				var no forbidden
				if errors.As(err, &no) && !known && path != "" && strings.Contains(no.Error(), path) {
					t.Errorf("the refusal names the path, which can hold the id of a device: %v", no)
				}
				if may := known && (!makes || mayMake); went != may {
					t.Errorf("make %v, %s %q left the program: %v", mayMake, method, path, went)
				} else if !may && !errors.As(err, &forbidden{}) {
					t.Errorf("make %v, %s %q: %v", mayMake, method, path, err)
				}
				tried++
			}
		}
		if want := map[bool]int{false: 7, true: 10}[mayMake]; len(passed.requests) != want {
			t.Errorf("make %v: %d of %d requests left the program, not %d", mayMake, len(passed.requests), tried, want)
		}
	}
}

func TestGateKeepsToAppleAndItsAddress(t *testing.T) {
	for _, address := range []string{
		"http://" + appleHost + "/v1/certificates",
		"https://" + appleHost + ":8443/v1/certificates",
		"https://" + appleHost + ":443/v1/certificates",
		"https://api.appstoreconnect.apple.com.example.org/v1/certificates",
		"https://example.org/v1/certificates",
		"https://appstoreconnect.apple.com/v1/certificates",
		"https://user@" + appleHost + "/v1/certificates",
		"https://" + appleHost + "/v1/%63ertificates",
		"https://" + appleHost + "/v1%2Fcertificates",
		"https://example.org\\@" + appleHost + "/v1/certificates",
	} {
		passed := &carried{}
		r, err := http.NewRequest(http.MethodGet, address, nil)
		if err != nil {
			continue // net/url does not take it either
		}
		if _, err := testClient(t, passed, true).http.Do(r); !errors.As(err, &forbidden{}) || len(passed.requests) > 0 {
			t.Errorf("%s: %v, %v", address, err, passed.requests)
		}
	}
	// What is made is told in the body. Nothing asks for a query there.
	made := &carried{}
	post, _ := http.NewRequest(http.MethodPost, "https://"+appleHost+"/v1/profiles?x=y", nil)
	if _, err := testClient(t, made, true).http.Do(post); !errors.As(err, &forbidden{}) || len(made.requests) > 0 {
		t.Errorf("POST with a query: %v", err)
	}
	// Another machine behind the same address, by the Host header, and the other way round.
	for _, hosts := range [][2]string{{appleHost, "example.org"}, {"example.org", appleHost}} {
		passed := &carried{}
		r, _ := http.NewRequest(http.MethodGet, "https://"+hosts[0]+"/v1/certificates", nil)
		r.Host = hosts[1]
		if _, err := testClient(t, passed, true).http.Do(r); !errors.As(err, &forbidden{}) || len(passed.requests) > 0 {
			t.Errorf("%v: %v", hosts, err)
		}
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	stranger := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect was followed to another machine, with the token: %v", r.Header["Authorization"] != nil)
	}))
	defer stranger.Close()
	for _, to := range []string{stranger.URL + "/v1/certificates", "https://" + appleHost + "/v1/devices", "/v1/profiles"} {
		for _, code := range []int{301, 302, 303, 307, 308} {
			a := newApple(t)
			a.refuse["GET /v1/certificates"] = []string{strconv.Itoa(code) + " " + to}
			r := a.run(t, aPlan(), t.TempDir(), "--make")
			if r.code != exitStopped || len(a.requests) != 1 {
				t.Errorf("%d to %s: exit code %d after %d requests", code, to, r.code, len(a.requests))
			}
			r.has(t, "follows no redirect", "nothing was made")
			// The same for something that is made: 307 would send it a second time.
			a = newApple(t)
			a.refuse["POST /v1/bundleIds"] = []string{strconv.Itoa(code) + " " + to}
			if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != exitUnsure || len(a.made) != 0 {
				t.Errorf("%d for a POST to %s: exit code %d, made %v", code, to, r.code, a.made)
			}
		}
	}
}

func TestNextPageElsewhereIsRefused(t *testing.T) {
	for _, next := range []string{
		"https://example.org/v1/certificates?cursor=1", "http://" + appleHost + "/v1/certificates?cursor=1",
		"https://" + appleHost + "/v1/certificates/CERTLIVE03", "//example.org/v1/certificates", "/v1/users", "/v1/devices",
	} {
		a := newApple(t)
		a.refuse["GET /v1/certificates"] = []string{`200 {"data":[],"links":{"next":"` + next + `"}}`}
		r := a.run(t, aPlan(), t.TempDir(), "--make")
		if r.code != exitStopped || len(a.requests) != 1 {
			t.Errorf("%s: exit code %d after %d requests", next, r.code, len(a.requests))
		}
		r.has(t, "this program does not send")
	}
}

func TestProxyOfTheEnvironmentIsNotUsed(t *testing.T) {
	if direct().(*http.Transport).Proxy != nil {
		t.Error("requests go through a proxy")
	}
}

// Only gate.go can reach a network, and nothing can start another program.
func TestImports(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil || len(sources) < 6 {
		t.Fatal(sources, err)
	}
	for _, name := range sources {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			path, _ := strconv.Unquote(i.Path.Value)
			network := path == "net" || strings.HasPrefix(path, "net/") && path != "net/url"
			if network && name != "gate.go" || slices.Contains([]string{"os/exec", "syscall", "unsafe", "C", "plugin"}, path) && (path != "syscall" || name != "main.go") {
				t.Errorf("%s imports %s", name, path)
			}
			if strings.Contains(strings.Split(path, "/")[0], ".") {
				t.Errorf("%s imports %s, and this program uses only the standard library", name, path)
			}
		}
	}
	raw, err := os.ReadFile("go.mod")
	if err != nil || strings.Contains(string(raw), "require") {
		t.Errorf("go.mod has requirements: %v", err)
	}
}

func TestTokenLivesTenMinutesAndIsRenewed(t *testing.T) {
	env := testEnv()
	k, err := readKey(func(n string) string { return env[n] })
	if err != nil {
		t.Fatal(err)
	}
	at := func(after time.Duration) string {
		text, err := k.token(now.Add(after))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	first := at(0)
	raw, err := base64.RawURLEncoding.DecodeString(strings.Split(first, ".")[1])
	if err != nil {
		t.Fatal(err)
	}
	from := now.Add(-30 * time.Second).Unix()
	want := `{"aud":"appstoreconnect-v1","exp":` + strconv.FormatInt(from+600, 10) + `,"iat":` + strconv.FormatInt(from, 10) + `,"iss":"` + testIssuer + `"}`
	if string(raw) != want {
		t.Errorf("the token says %s, not %s", raw, want)
	}
	if at(8*time.Minute) != first {
		t.Error("a new token although the old one is good")
	}
	second := at(9 * time.Minute)
	if second == first {
		t.Error("an old token in its last minute")
	}
	if at(17*time.Minute) != second || at(time.Hour) == second {
		t.Error("the second token is not kept, or not renewed")
	}
}

// Over a long run each request has a token that Apple still takes.
func TestLongRunRenewsItsToken(t *testing.T) {
	a, clock := newApple(t), now
	a.time = func() time.Time { return clock }
	env := testEnv()
	key, err := readKey(func(n string) string { return env[n] })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(a)
	defer server.Close()
	c := newClient(&program{apple: standIn{server}, now: func() time.Time { return clock }}, key, false, func(string) {})
	for range 5 {
		if _, err := c.list(t.Context(), "/v1/devices", url.Values{}); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(5 * time.Minute)
	}
	if len(a.tokens) != 3 { // minutes 0 and 5, 10 and 15, 20
		t.Errorf("%d tokens in 20 minutes", len(a.tokens))
	}
}

// Only the run with --make gets a client that may make things. The list of the iPhones has no order
// in its code today, so nothing else would show it.
func TestWhoMayMake(t *testing.T) {
	for file, call := range map[string]string{"iphones.go": "newClient(p, key, false, ", "profiles.go": "newClient(p, key, *makeThem, "} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(raw), "newClient(") != 1 || !strings.Contains(string(raw), call) {
			t.Errorf("%s has to have one client, from %s...)", file, call)
		}
	}
}

// Apple leaves out the last entry of a list and still counts it.
func TestListsThatAreCut(t *testing.T) {
	cut := func(path string, times int) func(http.RoundTripper) http.RoundTripper {
		return func(next http.RoundTripper) http.RoundTripper {
			return tripper(func(r *http.Request) (*http.Response, error) {
				answer, err := next.RoundTrip(r)
				if err != nil || r.Method != http.MethodGet || route(r.URL.Path) != path || times == 0 {
					return answer, err
				}
				var page map[string]any
				if err := errors.Join(json.NewDecoder(answer.Body).Decode(&page), answer.Body.Close()); err != nil {
					t.Fatal(err)
				}
				if data := page["data"].([]any); len(data) > 0 {
					page["data"] = data[:len(data)-1]
					times--
				}
				raw, err := json.Marshal(page)
				answer.Body, answer.ContentLength = io.NopCloser(bytes.NewReader(raw)), -1
				return answer, err
			})
		}
	}
	for path, want := range map[string]string{
		"/v1/certificates": "/v1/certificates: Apple shows only 3 of its 4 entries",
		"/v1/devices":      "/v1/devices: Apple shows only 5 of its 6 entries",
		"/v1/bundleIds":    "/v1/bundleIds: Apple shows only 0 of its 1 entries",
		"/v1/profiles":     "/v1/profiles: Apple shows only 0 of its 1 entries",
		"/v1/bundleIds/{id}/bundleIdCapabilities": "org.example.app.tunnel, its capabilities: /v1/bundleIds/{id}/bundleIdCapabilities: Apple shows only 1 of its 2 entries",
		"/v1/profiles/{id}/certificates":          "the certificates of a profile: /v1/profiles/{id}/certificates: Apple shows only 0 of its 1 entries",
		"/v1/profiles/{id}/devices":               "the devices of a profile: /v1/profiles/{id}/devices: Apple shows only 0 of its 1 entries",
	} {
		there := func() (*apple, *plan) {
			a, p := newApple(t), aPlan()
			a.addProfile("By somebody", a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS").id, "CERTLIVE03", "DEVPHONE01")
			return a, p
		}
		a, p := there()
		if path == "/v1/devices" {
			p.Devices = []string{"iPhone"} // two have that name, and the second one is not shown
		}
		dir := t.TempDir()
		r := runWith(t, a, t.Context(), cut(path, -1), p, dir, "--make")
		r.has(t, want, "nothing was made at Apple")
		if says := files(t, dir)["apple-says.txt"]; !strings.Contains(says, path+", which has ") || strings.Contains(says, "DEVPHONE") {
			t.Errorf("%s: it keeps what it was shown, and of a device nothing: %q", path, says)
		}
		if r.code != exitStopped || len(r.waits) != tries-1 {
			t.Errorf("%s: exit code %d after %d waits", path, r.code, len(r.waits))
		}
		a.wantMade(t)
		// Only for a moment: it reads again and goes on.
		a, p = there()
		if r := runWith(t, a, t.Context(), cut(path, 1), p, t.TempDir(), "--make"); r.code != 0 {
			t.Errorf("%s: exit code %d: %s", path, r.code, r.err)
		}
	}
	a, dir := newApple(t), t.TempDir()
	r := runWith(t, a, t.Context(), cut("/v1/devices", -1), noPlan, dir)
	r.has(t, "Apple shows only 5 of its 6 entries")
	if kept := files(t, dir); r.code != exitStopped || len(kept) != 1 || strings.Contains(kept["apple-says.txt"], "iPhone") {
		t.Errorf("exit code %d, the folder holds %v", r.code, kept)
	}
	// Without a number there is nothing to compare. It says so, once.
	a, dir = newApple(t), t.TempDir()
	a.refuse["GET /v1/devices"] = []string{`200 {"data":[{"type":"devices","id":"D","attributes":{"name":"One","deviceClass":"IPHONE","status":"ENABLED"}}],"links":{}}`}
	if r := a.run(t, noPlan, dir); r.code != 0 || strings.Count(files(t, dir)["apple-says.txt"], "Apple does not say how many entries /v1/devices has.") != 1 {
		t.Errorf("exit code %d, the folder holds %v", r.code, files(t, dir))
	}
	// A number that cannot be true is none. Beside an entry Apple writes 0 for everything.
	a, dir = newApple(t), t.TempDir()
	a.refuse["GET /v1/devices"] = []string{`200 {"data":[{"type":"devices","id":"D","attributes":{"name":"One","deviceClass":"IPHONE","status":"ENABLED"}}],"links":{},"meta":{"paging":{"total":0,"limit":200}}}`}
	if r := a.run(t, noPlan, dir); r.code != 0 || strings.Count(files(t, dir)["apple-says.txt"], "Apple says that /v1/devices has 0 entries, and shows 1.") != 1 {
		t.Errorf("exit code %d, the folder holds %v", r.code, files(t, dir))
	}
}

// A token that reads can do nothing else, and one that orders is sent with orders only.
func TestTokensThatCanOnlyRead(t *testing.T) {
	a := newApple(t) // it looks at the scope of every request
	r := a.run(t, aPlan(), t.TempDir(), "--make")
	r.has(t, "Apple takes a token that can only read: yes")
	if r.code != 0 {
		t.Error(r.err)
	}
	// If Apple reads its documentation in another way than we, it goes on without.
	a = newApple(t)
	a.noScopes = true
	r = a.run(t, aPlan(), t.TempDir())
	r.has(t, "Apple takes a token that can only read: no")
	if r.code != 0 || a.requests[0].URL.String() != a.requests[1].URL.String() || a.requests[1].URL.String() == a.requests[2].URL.String() {
		t.Errorf("exit code %d, %d requests: %s", r.code, len(a.requests), r.err)
	}
}

func TestKeyIsNeverInAnError(t *testing.T) {
	good := testEnv()
	dir := t.TempDir()
	file := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	other, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ofRSA, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Join(strings.Split(p8(testKey), "\n")[1:3], "")
	for name, c := range map[string]struct {
		change map[string]string
		want   string // "" = it is taken
	}{
		"base64, as the secret of the repository": {nil, ""},
		"base64 in several lines":                 {map[string]string{keyName: good[keyName][:60] + "\n" + good[keyName][60:] + "\n"}, ""},
		"the .p8 itself":                          {map[string]string{keyName: p8(testKey)}, ""},
		"files": {map[string]string{keyName: "", keyName + "_FILE": file("key.p8", p8(testKey)), issuerName: "", issuerName + "_FILE": file("issuer", testIssuer+"\n"),
			keyIDName: "", keyIDName + "_FILE": file("id", testKeyID+"\n")}, ""},
		"nothing":                   {map[string]string{keyName: "", issuerName: "", keyIDName: ""}, "neither APP_STORE_CONNECT_ISSUER_ID nor"},
		"no key":                    {map[string]string{keyName: ""}, "neither APP_STORE_CONNECT_PRIVATE_KEY nor"},
		"both forms":                {map[string]string{keyName + "_FILE": filepath.Join(dir, "key.p8")}, "are both set"},
		"the key where the path is": {map[string]string{keyName: "", keyName + "_FILE": body}, "the file that APP_STORE_CONNECT_PRIVATE_KEY_FILE names cannot be read"},
		"an empty file":             {map[string]string{keyName: "", keyName + "_FILE": file("empty", "\n")}, "is empty"},
		"half a key":                {map[string]string{keyName: p8(testKey)[:120]}, "is no key of Apple"},
		"the body alone":            {map[string]string{keyName: body}, "is no key of Apple"},
		"a damaged body":            {map[string]string{keyName: strings.Replace(p8(testKey), body[:10], "AAAAAAAAAA", 1)}, "is no key of Apple"},
		"a key for another curve":   {map[string]string{keyName: p8(other)}, "is no key of Apple"},
		"a key of RSA":              {map[string]string{keyName: p8(ofRSA)}, "is no key of Apple"},
	} {
		env := testEnv()
		maps.Copy(env, c.change)
		_, err := readKey(func(n string) string { return env[n] })
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, value := range env {
			for _, line := range strings.Fields(value) {
				if len(line) > 9 && strings.Contains(err.Error(), line) {
					t.Errorf("%s: the error holds a part of a value: %v", name, err)
				}
			}
		}
	}
}
