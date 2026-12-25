package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// contract reads a section of the examples that build-gateway reads too.
func contract[T any](t *testing.T, section string) []T {
	t.Helper()
	raw, err := os.ReadFile("../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	var s struct{ Cases []T }
	if err := json.Unmarshal(file[section], &s); err != nil || len(s.Cases) == 0 {
		t.Fatalf("section %s: %d cases, %v", section, len(s.Cases), err)
	}
	return s.Cases
}

// The service adds nothing for a build that fails, so the tool names the reports itself, unless
// the customer names something else or wants nothing back. The results are left to the service,
// but for an order that takes only signed ones: the Mac signs the patterns that it was given, and
// the tool can compare only what it has named with them.
func TestAndroid_Patterns(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Results struct {
			Patterns  []string `json:"patterns"`
			OnFailure []string `json:"patterns_on_failure"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Results.Patterns) == 0 || len(file.Results.OnFailure) == 0 {
		t.Fatalf("%+v, %v", file, err)
	}
	ours, reports, key := file.Results.Patterns, file.Results.OnFailure, readSamples(t).PublicKey
	aab, png := []string{"*.aab"}, []string{"*.png"}
	for _, c := range []struct {
		args               []string
		results, onFailure []string
	}{
		{nil, nil, reports},
		{[]string{"--result", "*.aab"}, aab, reports},
		{[]string{"--result-on-failure", "*.png"}, nil, png},
		{[]string{"--no-results"}, nil, nil},
		{[]string{"--no-results", "--result-on-failure", "*.png"}, nil, png},
		{[]string{"--signed-by", key}, ours, reports},
		{[]string{"--signed-by", key, "--result", "*.aab"}, aab, reports},
		{[]string{"--signed-by", key, "--result-on-failure", "*.png"}, ours, png},
	} {
		o, err := parseBuild(append([]string{"--command", "make", "--platform", "android"}, c.args...))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(o.results, c.results) || !slices.Equal(o.onFailure, c.onFailure) {
			t.Errorf("%.60q orders %q, of a failed build %q", c.args, o.results, o.onFailure)
		}
	}
	if o, err := parseBuild([]string{"--command", "make"}); err != nil || len(o.onFailure) != 0 {
		t.Errorf("a build for the iPhone orders %q of a failed build, %v", o.onFailure, err)
	}
	// With the action everything comes in the environment.
	t.Setenv("IOGRID_BUILD_RESULTS_ON_FAILURE", "*.png")
	if o, err := parseBuild([]string{"--command", "make", "--platform", "android"}); err != nil || !slices.Equal(o.onFailure, png) {
		t.Errorf("with patterns in the environment it orders %q of a failed build, %v", o.onFailure, err)
	}
}

// What the tool sends is one of the orders that build-gateway takes, and one for the iPhone looks
// as it always has, so that an older service takes it.
func TestAndroid_Orders(t *testing.T) {
	taken := map[string]bool{}
	for _, c := range contract[struct {
		Name   string
		On     bool
		Status int
		Body   map[string]any
	}](t, "orders") {
		for field := range c.Body {
			taken[field] = taken[field] || c.On && c.Status == 202
		}
	}
	reports := []any{"**/build/reports/**", "**/build/test-results/**/*.xml"}
	for _, c := range []struct {
		args      []string
		platform  any
		results   any
		onFailure any
	}{
		{nil, nil, []any{"build/**/*.ipa", "build/**/*.xcarchive", "build/**/*-iphonesimulator/*.app"}, nil},
		{[]string{"--platform", "ios"}, nil, []any{"build/**/*.ipa", "build/**/*.xcarchive", "build/**/*-iphonesimulator/*.app"}, nil},
		{[]string{"--platform", "android"}, "android", nil, reports}, // the service has the patterns of the results
		{[]string{"--platform", "android", "--no-results"}, "android", []any{}, nil},
		{[]string{"--platform", "android", "--result", "app/**/*.aab"}, "android", []any{"app/**/*.aab"}, reports},
	} {
		dir := t.TempDir()
		write(t, dir, "a", "x")
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/builds" {
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.WriteHeader(202)
				_, _ = io.WriteString(w, `{"build_id":"b1","status":"awaiting_source"}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		}))
		o, err := parseBuild(append([]string{"--command", "make", "--dir", dir, "--detach"}, c.args...))
		if err != nil {
			t.Fatal(err)
		}
		if code := runBuild(context.Background(), newBuildClient(srv.URL, "key", t.Logf), o, io.Discard); code != 0 {
			t.Errorf("%q: exit code %d", c.args, code)
		}
		srv.Close()
		platform, has := got["platform"]
		if platform != c.platform || has != (c.platform != nil) {
			t.Errorf("%q sends the platform %v", c.args, platform)
		}
		want, _ := json.Marshal(c.results)
		if sent, _ := json.Marshal(got["artifact_paths"]); string(sent) != string(want) {
			t.Errorf("%q wants back %s, want %s", c.args, sent, want)
		}
		sent, named := got["artifact_paths_on_failure"]
		if !reflect.DeepEqual(sent, c.onFailure) || named != (c.onFailure != nil) {
			t.Errorf("%q wants back of a failed build %v, want %v", c.args, sent, c.onFailure)
		}
		for field := range got {
			if c.platform != nil && !taken[field] {
				t.Errorf("%q sends the field %s, which no order for Android in the contract has", c.args, field)
			}
		}
	}
}

func TestAndroid_WrongCalls(t *testing.T) {
	t.Setenv("KEYSTORE", "made-up")
	for _, args := range [][]string{
		{"--platform", "windows"}, {"--platform", "Android"}, {"--platform", ""}, {"--platform", "android", "--xcode", "26.5"},
		{"--platform", "android", "--secret", "KEYSTORE"}, {"--platform", "windows", "--attach", "b1"},
	} {
		var wrong usageError
		if _, err := parseBuild(append([]string{"--command", "make"}, args...)); !errors.As(err, &wrong) || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestAndroid_KeysAsSecrets(t *testing.T) {
	for _, c := range contract[struct {
		Name, Value string
		Refused     bool
	}](t, "keys") {
		t.Setenv(c.Name, c.Value)
		for _, platform := range []string{"ios", "android"} {
			_, err := parseBuild([]string{"--command", "make", "--platform", platform, "--secret", c.Name})
			if (err != nil) != (c.Refused && platform == "android") {
				t.Errorf("%s, for %s: %v", c.Name, platform, err)
			}
			if err != nil && strings.Contains(err.Error(), c.Value) {
				t.Errorf("%s: the message shows the value", c.Name)
			}
		}
	}
}

func TestAndroid_KeysInTheSource(t *testing.T) {
	cases := contract[struct {
		Path, Text string
		Stopped    bool
	}](t, "source_files")
	for _, more := range []struct {
		text    string
		stopped bool
	}{
		{"storePassword made-up", true}, {"storePassword:made-up\r\n", true}, {"  key.password\t=\tmade-up", true}, {"storePassword==x", true},
		{"storePassword", false}, {"storePassword =", false}, {"storePassword = \r\nother = x", false}, {"! storePassword=x", false},
		{"=x", false}, {"passwordStore=x", false}, {"", false},
	} {
		cases = append(cases, struct {
			Path, Text string
			Stopped    bool
		}{"any.Properties", more.text, more.stopped})
	}
	for _, c := range cases {
		dir := t.TempDir()
		write(t, dir, c.Path, c.Text)
		for _, allowed := range [][]string{nil, {c.Path}} {
			src, err := pack(context.Background(), dir, nil, allowed)
			var keys *keyFilesError
			if stopped := errors.As(err, &keys); stopped != (c.Stopped && allowed == nil) || !stopped && err != nil {
				t.Errorf("%s with %q, allowed %q: %v", c.Path, c.Text, allowed, err)
			}
			if err != nil && strings.Contains(err.Error(), "made-up") {
				t.Errorf("%s: the message shows the password", c.Path)
			}
			if src != nil {
				_ = os.Remove(src.path)
			}
		}
	}
}

// The advice to pass a key as a secret would be wrong for the one that signs an Android app.
func TestAndroid_WhatToDoWithTheKey(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app/release.jks", "x")
	for platform, want := range map[string]bool{"": false, "android": true} {
		var said strings.Builder
		c := newBuildClient("http://127.0.0.1:1", "key", speaker(&said, false))
		if code := runBuild(context.Background(), c, &buildOptions{dir: dir, command: "x", platform: platform}, io.Discard); code != exitUsage {
			t.Errorf("exit code %d", code)
		}
		if got := strings.Contains(said.String(), "stays with you"); got != want || !strings.Contains(said.String(), "app/release.jks") {
			t.Errorf("%q: said:\n%s", platform, said.String())
		}
	}
}

// It is switched off there: the tool says so at once, and does not ask again and again.
func TestAndroid_SwitchedOff(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"error":"platform_off","message":"builds for Android are not switched on here"}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	write(t, dir, "a", "x")
	var said strings.Builder
	c := newBuildClient(srv.URL, "key", speaker(&said, false))
	c.first = time.Millisecond
	if code := runBuild(context.Background(), c, &buildOptions{dir: dir, command: "x", platform: "android"}, io.Discard); code != exitService || n.Load() != 1 ||
		!strings.Contains(said.String(), "not switched on here") {
		t.Errorf("exit code %d after %d calls; said:\n%s", code, n.Load(), said.String())
	}
}

// A build for Android runs on no Mac that the customer has ever heard of.
func TestAndroid_WhatTheToolSays(t *testing.T) {
	statusEvery = 5 * time.Millisecond
	dir := t.TempDir()
	write(t, dir, "a", "x")
	for _, c := range []struct {
		name string
		opts buildOptions
		view buildView
		want string
	}{
		{"in time", buildOptions{dir: dir, command: "x", platform: "android", maxWait: 50 * time.Millisecond},
			buildView{Platform: "android", Status: "queued", WaitingReason: "no machine for Android is connected"}, "no machine has begun within 50ms"},
		{"attached", buildOptions{attach: "b1"}, buildView{Platform: "android", Status: "running"}, "a machine has the build"},
		{"attached to one for the iPhone", buildOptions{attach: "b1"}, buildView{Platform: "ios", Status: "running"}, "a Mac has the build"},
	} {
		s, client, said := startService(t, c.view)
		s.hang = true
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		runBuild(ctx, client, &c.opts, io.Discard)
		cancel()
		if !strings.Contains(said.String(), c.want) || strings.HasPrefix(c.view.Platform, "a") && strings.Contains(said.String(), "Mac") {
			t.Errorf("%s: said:\n%s", c.name, said)
		}
		s.mu.Lock()
		if c.opts.command != "" && !slices.Contains(s.calls, "DELETE /v1/builds/b1") {
			t.Errorf("%s: %q", c.name, s.calls)
		}
		s.mu.Unlock()
	}
}
