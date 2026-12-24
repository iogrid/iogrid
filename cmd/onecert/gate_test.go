package main

import (
	"context"
	"crypto/elliptic"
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

	"crypto/ecdsa"
	"crypto/rand"
)

// carried counts what passes the gate.
type carried struct{ requests, bodies []string }

func (c *carried) RoundTrip(r *http.Request) (*http.Response, error) {
	c.requests = append(c.requests, r.Method+" "+r.URL.String())
	if r.Body != nil {
		c.bodies = append(c.bodies, string(must(io.ReadAll(r.Body))))
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

func testClient(t *testing.T, to carrier, order string) *client {
	t.Helper()
	env := testEnv()
	key, err := readKey(func(n string) string { return env[n] })
	if err != nil {
		t.Fatal(err)
	}
	return newClient(&program{apple: to, now: func() time.Time { return now }, sleep: func(context.Context, time.Duration) error { return nil }},
		key, []byte(order), func(string) {})
}

func send(c *client, method, address, body string) error {
	r, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		return err
	}
	answer, err := c.http.Do(r)
	if err == nil {
		_ = answer.Body.Close()
	}
	return err
}

const theOrder = `{"data":"the order"}`

func TestGateTakesTheListAndOneOrder(t *testing.T) {
	methods := []string{"GET", "POST", "DELETE", "PATCH", "PUT", "HEAD", "OPTIONS", "CONNECT", "TRACE", "get", "post", "delete", "QUERY"}
	paths := []string{
		list, list + "/CERT000001", list + "/", "/v1/certificates/CERT000001/relationships/passTypeId", "/v2/certificates", "/V1/certificates", "/v1/Certificates",
		"/v1//certificates", "//v1/certificates", "/v1/profiles/../certificates", "/v1/certificates/.", "/v1/certificates\n", "/v1/certificates?x", "/v1/certificates%2FC1",
		"", "/", "/v1", "/v1/devices", "/v1/profiles", "/v1/bundleIds", "/v1/bundleIdCapabilities", "/v1/users", "/v1/apps", "/v1/passTypeIds",
	}
	for _, order := range []string{"", theOrder} {
		for _, method := range methods {
			for _, path := range paths {
				for _, body := range []string{"", theOrder} {
					passed := &carried{}
					r := &http.Request{Method: method, Host: appleHost, URL: &url.URL{Scheme: "https", Host: appleHost, Path: path}, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
					_, err := testClient(t, passed, order).http.Do(r)
					may := path == list && (method == "GET" && body == "" || method == "POST" && order != "" && body == order)
					if went := len(passed.requests) == 1; went != may || !may && !errors.As(err, &forbidden{}) {
						t.Errorf("order %q, %s %q with %q left the program: %v, %v", order, method, path, body, went, err)
					}
				}
			}
		}
	}
}

func TestGateTakesTheOrderOnce(t *testing.T) {
	passed := &carried{}
	c := testClient(t, passed, theOrder)
	at := "https://" + appleHost + list
	for _, body := range []string{"", "{}", theOrder + " ", theOrder + theOrder, strings.ToUpper(theOrder)} { // not letter by letter
		if err := send(c, "POST", at, body); !errors.As(err, &forbidden{}) {
			t.Errorf("%q: %v", body, err)
		}
	}
	if err := send(c, "POST", at+"?x=y", theOrder); !errors.As(err, &forbidden{}) { // nothing asks for a query there
		t.Errorf("a query: %v", err)
	}
	if err := send(c, "POST", at, theOrder); err != nil || !slices.Equal(passed.bodies, []string{theOrder}) {
		t.Errorf("the order: %v, %v", err, passed.bodies)
	}
	for range 3 {
		if err := send(c, "POST", at, theOrder); !errors.As(err, &forbidden{}) {
			t.Errorf("a second one: %v", err)
		}
	}
	if err := send(c, "GET", at, ""); err != nil || len(passed.requests) != 2 {
		t.Errorf("a read afterwards: %v, %v", err, passed.requests)
	}
	// Also if the first one did not get there.
	broken := 0
	c = testClient(t, tripper(func(*http.Request) (*http.Response, error) { broken++; return nil, errors.New("cut") }), theOrder)
	for range 3 {
		if err := send(c, "POST", at, theOrder); err == nil {
			t.Error("no error")
		}
	}
	if broken != 1 {
		t.Errorf("it left the program %d times", broken)
	}
}

func TestGateKeepsToAppleAndItsAddress(t *testing.T) {
	for _, address := range []string{
		"http://" + appleHost + list, "https://" + appleHost + ":8443" + list, "https://" + appleHost + ":443" + list,
		"https://" + appleHost + ".example.org" + list, "https://example.org" + list, "https://appstoreconnect.apple.com" + list,
		"https://user@" + appleHost + list, "https://" + appleHost + "/v1/%63ertificates", "https://" + appleHost + "/v1%2Fcertificates",
	} {
		for method, body := range map[string]string{"GET": "", "POST": theOrder} {
			passed := &carried{}
			if err := send(testClient(t, passed, theOrder), method, address, body); !errors.As(err, &forbidden{}) || len(passed.requests) > 0 {
				t.Errorf("%s %s: %v, %v", method, address, err, passed.requests)
			}
		}
	}
	// Another machine behind the same address, by the Host header, and the other way round.
	for _, hosts := range [][2]string{{appleHost, "example.org"}, {"example.org", appleHost}} {
		passed := &carried{}
		r := must(http.NewRequest(http.MethodGet, "https://"+hosts[0]+list, nil))
		r.Host = hosts[1]
		if _, err := testClient(t, passed, theOrder).http.Do(r); !errors.As(err, &forbidden{}) || len(passed.requests) > 0 {
			t.Errorf("%v: %v", hosts, err)
		}
	}
}

// In this form Go sends the text behind the scheme and not the path that the gate looks at.
func TestGateRefusesAnOpaqueAddress(t *testing.T) {
	passed := &carried{}
	r := &http.Request{Method: http.MethodGet, Host: appleHost, Header: http.Header{},
		URL: &url.URL{Scheme: "https", Host: appleHost, Path: list, Opaque: "//" + appleHost + list + "/CERT000001"}}
	if _, err := testClient(t, passed, theOrder).http.Do(r); !errors.As(err, &forbidden{}) || len(passed.requests) > 0 {
		t.Errorf("%v, %v", err, passed.requests)
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	stranger := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect was followed to another machine, with the token: %v", r.Header["Authorization"] != nil)
	}))
	defer stranger.Close()
	for _, to := range []string{stranger.URL + list, "https://" + appleHost + list, "/v1/profiles"} {
		for _, code := range []string{"301 ", "302 ", "303 ", "307 ", "308 "} {
			a := newApple(t)
			a.answers["GET"] = []string{code + to}
			if r := a.run(t, requestOf(newKey), "--make"); r.code != exitStopped || len(a.requests) != 1 {
				t.Errorf("%s to %s: exit code %d after %d requests", code, to, r.code, len(a.requests))
			}
			a = newApple(t) // 307 would send the order a second time
			a.answers["POST"] = []string{code + to}
			if r := a.run(t, requestOf(newKey), "--make"); r.code != exitUnsure || a.orders() != 1 {
				t.Errorf("%s for the order to %s: exit code %d after %d orders", code, to, r.code, a.orders())
			}
		}
	}
}

func TestAnAnswerThatNeverComes(t *testing.T) {
	if d := testClient(t, &carried{}, "").http.Timeout; d <= 0 || d > time.Minute {
		t.Errorf("it waits %v for one answer", d)
	}
}

func TestProxyOfTheEnvironmentIsNotUsed(t *testing.T) {
	if direct().(*http.Transport).Proxy != nil {
		t.Error("requests go through a proxy")
	}
}

// Only gate.go can reach a network, nothing can start another program, and nothing makes a key.
func TestImports(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil || len(sources) < 6 {
		t.Fatal(sources, err)
	}
	for _, name := range sources {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, i := range must(parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)).Imports {
			path := must(strconv.Unquote(i.Path.Value))
			network := path == "net" || strings.HasPrefix(path, "net/") && path != "net/url"
			if network && name != "gate.go" || slices.Contains([]string{"os/exec", "syscall", "unsafe", "C", "plugin"}, path) && (path != "syscall" || name != "main.go") {
				t.Errorf("%s imports %s", name, path)
			}
			if strings.Contains(strings.Split(path, "/")[0], ".") {
				t.Errorf("%s imports %s, and this program uses only the standard library", name, path)
			}
		}
		if strings.Contains(string(must(os.ReadFile(name))), "GenerateKey") {
			t.Errorf("%s makes a key", name)
		}
	}
	if strings.Contains(string(must(os.ReadFile("go.mod"))), "require") {
		t.Error("go.mod has requirements")
	}
}

func TestTokenLivesTenMinutesAndIsRenewed(t *testing.T) {
	env := testEnv()
	k := must(readKey(func(n string) string { return env[n] }))
	at := func(after time.Duration) string { return must(k.token(now.Add(after))) }
	first := at(0)
	if at(8*time.Minute) != first {
		t.Error("a new token although the old one is good")
	}
	second := at(9 * time.Minute)
	if second == first {
		t.Error("an old token in its last minute")
	}
	if must(k.token(now.Add(9*time.Minute), "GET "+list)) == second {
		t.Error("a token that can do everything is taken for one that can only read")
	}
}

func TestKeyOfAppleIsNeverInAnError(t *testing.T) {
	other := p8(must(ecdsa.GenerateKey(elliptic.P384(), rand.Reader)))
	body := strings.Join(strings.Split(p8(testKey), "\n")[1:3], "")
	for name, c := range map[string]struct {
		change map[string]string
		want   string
	}{
		"nothing":                   {map[string]string{keyName: "", issuerName: "", keyIDName: ""}, "neither APP_STORE_CONNECT_ISSUER_ID nor"},
		"the key where the path is": {map[string]string{keyName: "", keyName + "_FILE": body}, "the file that APP_STORE_CONNECT_PRIVATE_KEY_FILE names cannot be read"},
		"a key in two ways":         {map[string]string{keyName + "_FILE": "key.p8"}, "APP_STORE_CONNECT_PRIVATE_KEY and APP_STORE_CONNECT_PRIVATE_KEY_FILE are both set"},
		"half a key":                {map[string]string{keyName: p8(testKey)[:120]}, "is no key of Apple"},
		"a key for another curve":   {map[string]string{keyName: other}, "is no key of Apple"},
	} {
		env := testEnv()
		maps.Copy(env, c.change)
		_, err := readKey(func(n string) string { return env[n] })
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), body[:20]) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
