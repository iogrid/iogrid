package server_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/testflight"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const (
	mySpace  = "7a1d6c9e-0000-4000-8000-000000000001"
	hers     = "7a1d6c9e-0000-4000-8000-000000000002"
	me       = "7a1d6c9e-0000-4000-8000-00000000000a"
	myBuild  = "0123456789abcdef0123456789abcdef"
	herBuild = "fedcba9876543210fedcba9876543210"
)

// noApple stands in for package testflight, which has its own tests.
type noApple struct {
	keys  map[string]*testflight.KeyInfo
	calls []string
	fail  error
	ended *time.Time
}

func (a *noApple) call(format string, with ...any) error {
	a.calls = append(a.calls, fmt.Sprintf(format, with...))
	return a.fail
}

func (a *noApple) Key(_ context.Context, workspace string) (*testflight.KeyInfo, error) {
	return a.keys[workspace], a.call("key %s", workspace)
}

func (a *noApple) SetKey(_ context.Context, workspace, user string, k *testflight.Key) (*testflight.KeyInfo, error) {
	if err := a.call("set %s by %s", workspace, user); err != nil {
		return nil, err
	}
	a.keys[workspace] = &testflight.KeyInfo{KeyID: "ABCDE12345", Kind: "team", SetAt: time.Unix(0, 0).UTC()}
	return a.keys[workspace], nil
}

func (a *noApple) RemoveKey(_ context.Context, workspace string) error {
	delete(a.keys, workspace)
	return a.call("remove %s", workspace)
}

func (a *noApple) Uploads(_ context.Context, workspace, build string) ([]testflight.Upload, error) {
	return nil, a.call("uploads %s %s", workspace, build)
}

func (a *noApple) Send(_ context.Context, workspace, user, build, file string) (*testflight.Upload, error) {
	if err := a.call("send %s %s %q by %s", workspace, build, file, user); err != nil {
		return nil, err
	}
	return &testflight.Upload{BuildID: build, File: "Demo.ipa", State: testflight.Uploading, EndedAt: a.ended}, nil
}

// testFlightServer has one build of each workspace that has succeeded, and one of mine that has failed.
func testFlightServer(t *testing.T, apple server.TestFlight) (*httptest.Server, *bytes.Buffer) {
	t.Helper()
	st, files := store.NewInMemory(nil), s3artifact.NewInMemory()
	kept := func(name, key, content string) builds.Artifact {
		if err := files.Put(t.Context(), key, "", strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		return builds.Artifact{Name: name, Key: key, SizeBytes: int64(len(content)), SHA256: sumOf(content)}
	}
	for _, b := range []builds.Build{
		{ID: myBuild, WorkspaceID: mySpace, Status: builds.StatusFailed, Job: builds.Job{Platform: "ios", Source: builds.SourceUpload,
			ArtifactsOnFailure: []builds.Artifact{kept("tests.mp4", "film", "0123456789"), kept("a-page.html", "page", "<script>"), kept("Home-screen.png", "picture", "png")}}},
		{ID: herBuild, WorkspaceID: hers, Status: builds.StatusSucceeded, Job: builds.Job{Platform: "ios", Source: builds.SourceUpload,
			Artifacts: []builds.Artifact{kept("tests.mp4", "her film", "hers"), kept("Demo.ipa", "her app", "app")}}},
	} {
		b.SubmittedAt = time.Now()
		if err := st.Create(t.Context(), &b, 5); err != nil {
			t.Fatal(err)
		}
	}
	keys := auth.NewStaticValidator()
	keys.Add("my-key", auth.Identity{WorkspaceID: mySpace, UserID: me})
	keys.Add("her-key", auth.Identity{WorkspaceID: hers})
	log := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(server.LargerBodies))
	server.New(server.Deps{Validator: keys, ServiceToken: "s3cret", DispatchToken: "dispatch", Logger: logger, TestFlight: apple, Service: builds.NewService(builds.Options{
		Store: st, Dispatcher: workloadclient.NewInMemory(nil), Storage: files, Credit: credittest.New(), Logger: logger})})(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return ts, log
}

func aP8(t *testing.T) string {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))
}

func keyBody(t *testing.T, id, private string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"key_id": id, "issuer_id": "57246542-96fe-1a63-e053-0824d011072a", "private_key": private})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The two doors: with an API key, and through the website for a person who is signed in.
var doors = map[string]struct {
	key, build, apiKey string
	headers            map[string]string
}{
	"with an API key": {key: "/v1/apple-key", build: "/v1/builds/", apiKey: "my-key"},
	"on the website": {key: "/internal/v1/workspaces/" + mySpace + "/apple-key", build: "/internal/v1/workspaces/" + mySpace + "/builds/", apiKey: "s3cret",
		headers: map[string]string{"X-Iogrid-User-Id": me}},
}

func TestAnAppleKeyComesInAndNeverOut(t *testing.T) {
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			apple := &noApple{keys: map[string]*testflight.KeyInfo{}}
			ts, log := testFlightServer(t, apple)
			private := aP8(t)
			var said strings.Builder
			ask := func(status int, method, body string) string {
				t.Helper()
				b, h := expect(t, ts, status, method, door.key, door.apiKey, body, door.headers)
				if h.Get("Cache-Control") != "no-store" {
					t.Errorf("%s: a browser may keep the answer: %q", method, h.Get("Cache-Control"))
				}
				said.WriteString(b)
				return strings.TrimSpace(b)
			}
			if b := ask(200, "GET", ""); b != `{"key":null}` {
				t.Errorf("none yet: %s", b)
			}
			const there = `{"key":{"key_id":"ABCDE12345","kind":"team","set_at":"1970-01-01T00:00:00Z"}}`
			if b := ask(200, "PUT", keyBody(t, "ABCDE12345", private)); b != there {
				t.Errorf("set: %s", b)
			}
			if b := ask(200, "GET", ""); b != there {
				t.Errorf("there: %s", b)
			}
			for field, body := range map[string]string{
				"key_id":      keyBody(t, private, private),
				"private_key": keyBody(t, "ABCDE12345", private[:100]),
				"password":    `{"password":"x"}`,
			} {
				if b := ask(400, "PUT", body); !strings.Contains(b, `"field":"`+field+`"`) {
					t.Errorf("%s is wrong: %s", field, b)
				}
			}
			ask(400, "PUT", `{"private_key":"`+strings.ReplaceAll(private, "\n", " "))
			ask(204, "DELETE", "")
			if want := []string{"key " + mySpace, "set " + mySpace + " by " + me, "key " + mySpace, "remove " + mySpace}; strings.Join(apple.calls, ", ") != strings.Join(want, ", ") {
				t.Errorf("asked %q, want %q", apple.calls, want)
			}
			for what, text := range map[string]string{"an answer": said.String(), "the log": log.String()} {
				for _, line := range strings.Split(strings.TrimSpace(private), "\n") {
					if strings.Contains(text, line[:20]) {
						t.Errorf("%s has a line of the key", what)
					}
				}
			}
		})
	}
}

func TestAnAppGoesToTestFlight(t *testing.T) {
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			apple := &noApple{}
			ts, _ := testFlightServer(t, apple)
			path := door.build + myBuild + "/testflight"
			ask := func(status int, method, body string) (string, http.Header) {
				t.Helper()
				b, h := expect(t, ts, status, method, path, door.apiKey, body, door.headers)
				if h.Get("Cache-Control") != "no-store" {
					t.Errorf("%s: a browser may keep the answer", method)
				}
				return strings.TrimSpace(b), h
			}
			if b, _ := ask(200, "GET", ""); b != `{"uploads":[]}` {
				t.Errorf("none yet: %s", b)
			}
			if b, _ := ask(202, "POST", ""); !strings.Contains(b, `"state":"uploading"`) {
				t.Errorf("sent: %s", b)
			}
			ask(202, "POST", `{"file":"Demo.ipa"}`)
			ask(400, "POST", `{"file":`)
			ask(400, "POST", `{"fiel":"Demo.ipa"}`)
			now := time.Now()
			apple.ended = &now
			ask(200, "POST", "{}")
			begin := "send " + mySpace + " " + myBuild
			if want := []string{"uploads " + mySpace + " " + myBuild, begin + ` "" by ` + me, begin + ` "Demo.ipa" by ` + me, begin + ` "" by ` + me}; strings.Join(apple.calls, ", ") != strings.Join(want, ", ") {
				t.Errorf("asked %q, want %q", apple.calls, want)
			}
			for _, c := range []struct {
				err    error
				status int
				code   string
				again  bool
			}{
				{&testflight.Problem{Code: testflight.NoKey, Message: "words"}, 409, "no_apple_key", false},
				{&testflight.Problem{Code: testflight.KeyChanged, Message: "words"}, 409, "apple_key_changed", false},
				{&testflight.Problem{Code: testflight.NotFinished, Message: "words"}, 409, "build_not_finished", false},
				{&testflight.Problem{Code: testflight.NotForStore, Message: "words"}, 422, "not_for_testflight", false},
				{&testflight.Problem{Code: testflight.TooMany, Message: "words"}, 429, "too_many_uploads", true},
				{fmt.Errorf("the key: %w", testflight.ErrAway), 503, "apple_away", true},
				{fmt.Errorf("the build: %w", builds.ErrNotFound), 404, "not_found", false},
				{builds.ErrWorkspaceClosed, 410, "workspace_closed", false},
			} {
				apple.fail = c.err
				if b, h := ask(c.status, "POST", "{}"); !strings.Contains(b, `"error":"`+c.code+`"`) || (h.Get("Retry-After") != "") != c.again {
					t.Errorf("%v: %s, again after %q", c.err, b, h.Get("Retry-After"))
				}
			}
			apple.calls = nil
			expect(t, ts, 404, "POST", door.build+"nonsense/testflight", door.apiKey, "", door.headers)
			if len(apple.calls) > 0 {
				t.Errorf("no id of a build: %q", apple.calls)
			}
		})
	}
}

func TestTestFlightIsForWhoMay(t *testing.T) {
	apple := &noApple{keys: map[string]*testflight.KeyInfo{}}
	ts, _ := testFlightServer(t, apple)
	inside := "/internal/v1/workspaces/" + mySpace
	for _, path := range []string{"/v1/apple-key", "/v1/builds/" + myBuild + "/testflight", inside + "/apple-key", inside + "/builds/" + myBuild, inside + "/builds/" + myBuild + "/testflight",
		inside + "/builds/" + myBuild + "/shown/tests.mp4"} {
		expect(t, ts, 401, "GET", path, "", "", nil)
		if strings.HasPrefix(path, "/v1/") {
			expect(t, ts, 401, "GET", path, "s3cret", "", nil)
		} else {
			expect(t, ts, 401, "GET", path, "my-key", "", nil)
		}
	}
	expect(t, ts, 404, "POST", "/v1/builds/"+herBuild+"/testflight", "my-key", "", nil)
	if len(apple.calls) > 0 {
		t.Errorf("it was asked: %q", apple.calls)
	}

	off, _ := testFlightServer(t, nil)
	for _, path := range []string{"/v1/apple-key", "/v1/builds/" + myBuild + "/testflight"} {
		if b, _ := expect(t, off, 503, "GET", path, "my-key", "", nil); !strings.Contains(b, "no_testflight") {
			t.Errorf("without it: %s", b)
		}
	}
}

// Apple is asked about each key, so nobody tries them out with our service.
func TestOnlyAFewKeysInAMinute(t *testing.T) {
	ts, _ := testFlightServer(t, &noApple{keys: map[string]*testflight.KeyInfo{}})
	body := keyBody(t, "ABCDE12345", aP8(t))
	for range 10 {
		expect(t, ts, 200, "PUT", "/v1/apple-key", "my-key", body, nil)
	}
	for name, door := range doors { // both doors count the workspace
		if _, h := expect(t, ts, 429, "PUT", door.key, door.apiKey, body, door.headers); h.Get("Retry-After") == "" {
			t.Errorf("%s: nothing says when", name)
		}
	}
	expect(t, ts, 200, "GET", "/v1/apple-key", "my-key", "", nil)
	expect(t, ts, 200, "PUT", "/v1/apple-key", "her-key", body, nil)
}

func TestThePageOfABuildShowsItsFilm(t *testing.T) {
	ts, _ := testFlightServer(t, nil)
	const inside = "/internal/v1/workspaces/" + mySpace + "/builds/"
	b, _ := expect(t, ts, 200, "GET", inside+myBuild, "s3cret", "", nil)
	if !strings.Contains(b, `"status":"failed"`) ||
		!strings.Contains(b, `"shown":[{"name":"tests.mp4","type":"video/mp4","size_bytes":10},{"name":"Home-screen.png","type":"image/png","size_bytes":3}]`) {
		t.Errorf("the page: %s", b)
	}
	film := inside + myBuild + "/shown/tests.mp4"
	b, h := expect(t, ts, 200, "GET", film, "s3cret", "", nil)
	if b != "0123456789" || h.Get("Content-Type") != "video/mp4" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "private, no-cache" || h.Get("Accept-Ranges") != "bytes" {
		t.Errorf("the film: %q, %v", b, h)
	}
	if b, h := expect(t, ts, 206, "GET", film, "s3cret", "", map[string]string{"Range": "bytes=4-6"}); b != "456" || h.Get("Content-Range") != "bytes 4-6/10" {
		t.Errorf("a part of it: %q, %v", b, h)
	}
	expect(t, ts, 304, "GET", film, "s3cret", "", map[string]string{"If-None-Match": h.Get("ETag")})
	if _, h := expect(t, ts, 200, "GET", inside+myBuild+"/shown/Home-screen.png", "s3cret", "", nil); h.Get("Content-Type") != "image/png" {
		t.Errorf("the picture: %v", h)
	}
	for what, path := range map[string]string{
		"a page that could run on our website": inside + myBuild + "/shown/a-page.html",
		"one that is not there":                inside + myBuild + "/shown/other.mp4",
		"a film of another workspace":          inside + herBuild + "/shown/tests.mp4",
		"a build of another workspace":         inside + herBuild,
		"an app":                               "/internal/v1/workspaces/" + hers + "/builds/" + herBuild + "/shown/Demo.ipa",
		"no id":                                inside + "nonsense",
	} {
		if b, h := expect(t, ts, 404, "GET", path, "s3cret", "", nil); !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
			t.Errorf("%s: %q, %v", what, b, h)
		}
	}
}
