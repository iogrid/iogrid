package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// sender answers like the routes for TestFlight of build-gateway (docs/adr/0031), and passes the rest to builds. The first question
// how an upload stands goes wrong.
type sender struct {
	t *testing.T

	mu     sync.Mutex
	calls  []string
	bodies []map[string]string
	key    *appleKey
	stands []appUpload // the first answers the order, and then one after the other; the last one stays
	status int         // it says no
	code   string
	asked  func() // called when somebody asks how it stands
	builds http.Handler
}

func (s *sender) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	apple := r.URL.Path == "/v1/apple-key" || strings.HasSuffix(r.URL.Path, "/testflight")
	if !apple && s.builds != nil {
		s.builds.ServeHTTP(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer key" {
		s.t.Errorf("%s %s without the key", r.Method, r.URL)
	}
	what := r.Method + " " + r.URL.Path
	again := slices.Contains(s.calls, what)
	s.calls = append(s.calls, what)
	if r.ContentLength > 0 {
		body := map[string]string{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.t.Error(err)
		}
		s.bodies = append(s.bodies, body)
	}
	answer := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if s.status != 0 {
		answer(s.status, map[string]string{"error": s.code, "message": "because of " + s.code})
		return
	}
	switch what {
	case "GET /v1/apple-key":
		answer(200, map[string]any{"key": s.key})
	case "PUT /v1/apple-key":
		answer(200, map[string]any{"key": appleKey{ID: s.bodies[len(s.bodies)-1]["key_id"], Kind: "team", SetAt: time.Now()}})
	case "DELETE /v1/apple-key":
		w.WriteHeader(204)
	case "POST /v1/builds/b1/testflight":
		answer(202, s.stands[0])
	case "GET /v1/builds/b1/testflight":
		if !again {
			answer(502, nil)
			return
		}
		if len(s.stands) > 1 {
			s.stands = s.stands[1:]
		}
		if s.asked != nil {
			s.asked()
		}
		answer(200, map[string]any{"uploads": []appUpload{{File: "Other.ipa", State: "failed", Message: "of another app"}, s.stands[0]}})
	default:
		s.t.Errorf("unexpected call: %s", what)
	}
}

func startSender(t *testing.T, s *sender) (*buildClient, *strings.Builder) {
	t.Helper()
	testFlightEvery = 5 * time.Millisecond
	s.t = t
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	t.Setenv("IOGRID_API_KEY", "key")
	t.Setenv("IOGRID_BUILD_URL", srv.URL)
	said, mu := &strings.Builder{}, sync.Mutex{}
	c := newBuildClient(srv.URL, "key", func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(said, format+"\n", args...)
	})
	c.first = time.Millisecond
	return c, said
}

func on(state, message string) appUpload {
	return appUpload{File: "App.ipa", State: state, Message: message}
}

// It ends with 0 only when Apple has said yes, and with Apple's reason when Apple has said no.
func TestTestFlight_UntilAppleHasDecided(t *testing.T) {
	for _, c := range []struct {
		last appUpload
		want int
	}{
		{on("ready", "Version 1.2 (3) is ready in TestFlight."), 0},
		{on("failed", "Apple does not take Version 1.2 (3). Apple says: the icon is missing"), exitTestFlight},
		{on("question", "Apple asks one question first."), exitTestFlight},
	} {
		s := &sender{stands: []appUpload{on("uploading", "Uploading to Apple: 10 %."), on("uploading", "Uploading to Apple: 10 %."), on("checking", "Apple is checking it."), c.last}}
		client, said := startSender(t, s)
		if code := client.toTestFlight(context.Background(), "b1", "", false); code != c.want {
			t.Errorf("%s: exit code %d, want %d", c.last.State, code, c.want)
		}
		if n := strings.Count(strings.Join(s.calls, "\n"), "POST"); n != 1 {
			t.Errorf("%s: ordered %d times", c.last.State, n)
		}
		at := 0
		for _, text := range []string{"TestFlight: Uploading to Apple: 10 %.\n", "TestFlight: Apple is checking it.\n", "TestFlight: " + c.last.Message + "\n"} {
			next := strings.Index(said.String(), text)
			if next < at || strings.Count(said.String(), text) != 1 {
				t.Errorf("%s: said:\n%s\nwant once and in its place: %s", c.last.State, said, text)
			}
			at = next
		}
		if strings.Contains(said.String(), "of another app") {
			t.Errorf("it speaks of another app of the build:\n%s", said)
		}
	}
}

func TestTestFlight_NoWaitAndCtrlC(t *testing.T) {
	s := &sender{stands: []appUpload{on("uploading", "Getting ready.")}}
	client, said := startSender(t, s)
	if code := client.toTestFlight(context.Background(), "b1", "App.ipa", true); code != 0 || len(s.calls) != 1 || s.bodies[0]["file"] != "App.ipa" {
		t.Errorf("--no-wait: exit code %d after %q with %v", code, s.calls, s.bodies)
	}
	if !strings.Contains(said.String(), `"iogrid build testflight b1 --file 'App.ipa'" shows how it stands`) {
		t.Errorf("--no-wait: said:\n%s", said)
	}
	// An app that is there already, or that Apple has refused, is no upload on its way.
	s.stands = []appUpload{on("ready", "It is ready.")}
	if code := client.toTestFlight(context.Background(), "b1", "", true); code != 0 || strings.Count(said.String(), "goes on without the tool") != 1 {
		t.Errorf("--no-wait of one that is there: exit code %d, said:\n%s", code, said)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s = &sender{stands: []appUpload{on("checking", "Apple is checking it.")}, asked: cancel}
	client, said = startSender(t, s)
	if code := client.toTestFlight(ctx, "b1", "", false); code != exitCancelled || !strings.Contains(said.String(), `ioGrid goes on without the tool; "iogrid build testflight b1" shows how it stands`) {
		t.Errorf("Ctrl-C: exit code %d, said:\n%s", code, said)
	}
	if slices.ContainsFunc(s.calls, func(c string) bool { return strings.HasPrefix(c, "DELETE") }) {
		t.Errorf("Ctrl-C called %q", s.calls)
	}
}

func TestTestFlight_Refused(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		want   int
		says   string
	}{
		{409, "no_apple_key", exitUsage, "iogrid build apple-key --help"},
		{409, "build_not_finished", exitTestFlight, "because of build_not_finished"},
		{422, "no_app", exitTestFlight, "because of no_app"},
		{422, "several_apps", exitTestFlight, "iogrid build testflight b1 --file NAME"},
		{503, "no_testflight", exitService, "because of no_testflight"},
		{404, "not_found", exitService, "because of not_found"},
		{404, "", exitService, "this service cannot send apps to TestFlight yet"},
	} {
		s := &sender{status: c.status, code: c.code}
		client, said := startSender(t, s)
		if code := client.toTestFlight(context.Background(), "b1", "", false); code != c.want || len(s.calls) != 1 || !strings.Contains(said.String(), c.says) {
			t.Errorf("%d %s: exit code %d after %d calls, want %d after one; said:\n%s", c.status, c.code, code, len(s.calls), c.want, said)
		}
	}
}

func TestTestFlight_AfterTheBuild(t *testing.T) {
	statusEvery = 5 * time.Millisecond
	run := func(view buildView, key *appleKey, o buildOptions) (int, *sender, *service, string) {
		view.ID = "b1"
		b := &service{t: t, view: view, ended: make(chan struct{})}
		s := &sender{key: key, builds: b, stands: []appUpload{on("uploading", "Uploading."), on("ready", "It is ready.")}}
		client, said := startSender(t, s)
		o.dir, o.testFlight = t.TempDir(), true
		write(t, o.dir, "a", "x")
		code := runBuild(context.Background(), client, &o, io.Discard)
		return code, s, b, said.String()
	}
	key := &appleKey{ID: "ABCDE12345", Kind: "team"}

	// It asks first: a build costs money.
	code, s, b, said := run(buildView{Status: "succeeded"}, nil, buildOptions{command: "make"})
	if code != exitUsage || len(b.calls) != 0 || len(s.calls) != 1 || !strings.Contains(said, noAppleKey) {
		t.Errorf("without a key: exit code %d after %q and %q; said:\n%s", code, s.calls, b.calls, said)
	}
	code, s, _, said = run(buildView{Status: "succeeded"}, key, buildOptions{command: "make"})
	if code != 0 || !slices.Contains(s.calls, "POST /v1/builds/b1/testflight") || !strings.HasSuffix(said, "TestFlight: It is ready.\n") {
		t.Errorf("exit code %d after %q; said:\n%s", code, s.calls, said)
	}
	if code, s, _, said = run(buildView{Status: "succeeded"}, key, buildOptions{attach: "b1"}); code != 0 || !slices.Contains(s.calls, "POST /v1/builds/b1/testflight") {
		t.Errorf("--attach: exit code %d after %q; said:\n%s", code, s.calls, said)
	}
	if code, s, _, _ = run(buildView{Status: "failed", ExitCode: 65}, key, buildOptions{command: "make"}); code != 65 || len(s.calls) != 1 {
		t.Errorf("a failed build: exit code %d after %q", code, s.calls)
	}
}

func TestTestFlight_Options(t *testing.T) {
	t.Setenv("IOGRID_BUILD_COMMAND", "")
	t.Setenv("IOGRID_BUILD_RESULTS", "")
	for _, bad := range [][]string{
		{"--command", "x", "--testflight", "--detach"}, {"--command", "x", "--testflight", "--platform", "android"},
		{"--test", "App", "--testflight"}, {"--command", "x", "--testflight", "--no-results"}, {"--command", "x", "--no-wait"},
	} {
		var wrong usageError
		if _, err := parseBuild(bad); !errors.As(err, &wrong) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	for _, args := range [][]string{{"--command", "x", "--testflight", "--no-wait"}, {"--attach", "b1", "--testflight"}} {
		o, err := parseBuild(args)
		if err != nil || !o.testFlight || !strings.HasSuffix(o.attachTo("b1"), " --testflight") {
			t.Errorf("%q: %+v, %v", args, o, err)
		}
	}

	s := &sender{stands: []appUpload{on("uploading", "Uploading.")}}
	startSender(t, s)
	say := func(string, ...any) {}
	for _, args := range [][]string{{"b1", "--no-wait", "--file", "App.ipa"}, {"--file", "App.ipa", "--no-wait", "b1"}} {
		if code, err := runTestFlight(context.Background(), args, say); code != 0 || err != nil || s.bodies[len(s.bodies)-1]["file"] != "App.ipa" {
			t.Errorf("%q: %d, %v, sent %v", args, code, err, s.bodies)
		}
	}
	sent := len(s.calls)
	for _, bad := range [][]string{{}, {"b1", "b2"}, {"../b1"}, {"b1", "--what"}} {
		var wrong usageError
		if _, err := runTestFlight(context.Background(), bad, say); !errors.As(err, &wrong) || len(s.calls) != sent {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestAppleKey(t *testing.T) {
	made, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(made)
	if err != nil {
		t.Fatal(err)
	}
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	const issuer = "57246542-96fe-1a63-e053-0824d011072a"
	dir := t.TempDir()
	write(t, dir, "AuthKey_ABCDE12345.p8", private)
	write(t, dir, "mine.p8", private)
	write(t, dir, "AuthKey_OTHER12345.p8", "-----BEGIN OPENSSH PRIVATE KEY-----\n")
	file := filepath.Join(dir, "AuthKey_ABCDE12345.p8")

	run := func(s *sender, args ...string) (string, int, error) {
		startSender(t, s)
		var said strings.Builder
		code, err := runAppleKey(context.Background(), args, func(format string, a ...any) { fmt.Fprintf(&said, format+"\n", a...) }, &said)
		if text := fmt.Sprint(said.String(), err); strings.Contains(text, private[40:80]) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(private))[60:100]) {
			t.Errorf("the tool shows the key, with %d words", len(args))
		}
		return said.String(), code, err
	}
	for _, c := range []struct {
		args []string
		want map[string]string
	}{
		{[]string{"--file", file, "--issuer", issuer}, map[string]string{"key_id": "ABCDE12345", "issuer_id": issuer}},
		{[]string{"--file", file, "--individual"}, map[string]string{"key_id": "ABCDE12345", "issuer_id": ""}},
		{[]string{"--file", filepath.Join(dir, "mine.p8"), "--key-id", "FGHIJ67890", "--individual"}, map[string]string{"key_id": "FGHIJ67890", "issuer_id": ""}},
	} {
		s := &sender{}
		said, code, err := run(s, c.args...)
		if code != 0 || err != nil || len(s.bodies) != 1 || !strings.Contains(said, "your Apple key "+c.want["key_id"]) {
			t.Errorf("%q: %d, %v, sent %d; said:\n%s", c.args, code, err, len(s.bodies), said)
			continue
		}
		for name, want := range c.want {
			if s.bodies[0][name] != want {
				t.Errorf("%q: %s = %q, want %q", c.args, name, s.bodies[0][name], want)
			}
		}
		if s.bodies[0]["private_key"] != private {
			t.Errorf("%q: sent another key than the one in the file", c.args)
		}
	}

	for _, bad := range [][]string{
		{"--file", file}, {"--file", file, "--issuer", issuer, "--individual"}, {"--issuer", issuer}, {"--key-id", "ABCDE12345"},
		{"--file", filepath.Join(dir, "mine.p8"), "--individual"}, {"--file", filepath.Join(dir, "gone_Key_ABCDE12345.p8"), "--individual"},
		{"--file", filepath.Join(dir, "AuthKey_OTHER12345.p8"), "--individual"}, {"--delete", "--file", file}, {private},
		{"--individual", "--file", private}, {"--file", file, "--issuer", private}, {"--individual", "--file", base64.StdEncoding.EncodeToString([]byte(private))},
	} {
		s := &sender{}
		var wrong usageError
		if _, _, err := run(s, bad...); !errors.As(err, &wrong) || len(s.calls) != 0 {
			t.Errorf("%d words from %.20q: %v after %q", len(bad), bad[0], err, s.calls)
		}
	}
	for _, code := range []string{"validation_failed", "apple_refuses_key"} {
		var wrong usageError
		if _, _, err := run(&sender{status: 422, code: code}, "--file", file, "--individual"); !errors.As(err, &wrong) || !strings.Contains(err.Error(), "because of "+code) {
			t.Errorf("%s: %v", code, err)
		}
	}

	if said, _, err := run(&sender{}); err != nil || said != "no Apple key\n" {
		t.Errorf("without a key: %v, %q", err, said)
	}
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.Local)
	if said, _, err := run(&sender{key: &appleKey{ID: "ABCDE12345", Kind: "team", SetAt: at}}); err != nil || said != "ABCDE12345  team key, given on 2027-01-01\n" {
		t.Errorf("with a key: %v, %q", err, said)
	}
	s := &sender{}
	if said, _, err := run(s, "--delete"); err != nil || !slices.Equal(s.calls, []string{"DELETE /v1/apple-key"}) || !strings.Contains(said, "until you revoke it") {
		t.Errorf("--delete: %v after %q; said:\n%s", err, s.calls, said)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the file of the key: %v", err)
	}
}
