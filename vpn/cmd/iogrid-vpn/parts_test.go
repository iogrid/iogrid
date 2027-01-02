//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/earn"
	"github.com/iogrid/iogrid/vpn/grow"
)

func TestThePartsForTheApp(t *testing.T) {
	dir := t.TempDir()
	m := &grow.Mac{Root: dir, Daemon: earn.Daemon{Socket: filepath.Join(dir, "s")}, Looks: func() grow.Looks { return grow.Looks{} },
		Open: func(context.Context) []string { return nil }, Pause: time.Millisecond, Starts: time.Millisecond}
	var out, no bytes.Buffer
	nothing := strings.NewReader("")
	if err := parts(t.Context(), m, false, nil, nothing, &out, &no); err != nil || no.Len() > 0 || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("%v %q %q", err, out.String(), no.String())
	}
	var a grow.Answer
	if err := json.Unmarshal(out.Bytes(), &a); err != nil || len(a.Parts) != 5 {
		t.Errorf("%v %+v", err, a)
	}
	// macOS hands on only what stands where faults go, when a command as root ends with one.
	for args, want := range map[string]string{
		"on iphone":          `{"error":"broken"}`,
		"on iphone --agreed": `{"error":"broken"}`,
		"add":                `{"error":"not_allowed"}`,
		"remove":             `{"error":"not_allowed"}`,
		"join":               `{"error":"broken","words":"This command reads one line from its input: {\"token\":\"...\"}"}`,

		"remove --keep iphone,settings --forget": `{"error":"not_allowed"}`,
	} {
		out.Reset()
		no.Reset()
		if err := parts(t.Context(), m, false, strings.Fields(args), nothing, &out, &no); !errors.Is(err, errSaid) || out.Len() > 0 || no.String() != want+"\n" {
			t.Errorf("%q: %v %q %q", args, err, out.String(), no.String())
		}
	}
	for line, want := range map[string]string{"{\"token\":\"a.b\"}\n": "a.b", `{"token":"a.b"}`: "a.b", `{"token":""}`: "", "a.b\n": "", `{"token":7}`: ""} {
		if got, err := tokenFrom(strings.NewReader(line)); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", line, got, err)
		}
	}
	out.Reset()
	no.Reset()
	if err := parts(t.Context(), m, false, []string{"sizes"}, nothing, &out, &no); err != nil || out.String() != `{"kept_can":[],"always_bytes":0}`+"\n" {
		t.Errorf("%v %q %q", err, out.String(), no.String())
	}
	var ran string
	m.Removes = "the script"
	m.Run = func(_ context.Context, _ func(string), command ...string) error {
		ran = strings.Join(command[3:], " ")
		return nil
	}
	if err := parts(t.Context(), m, true, []string{"remove", "--keep", "iphone,settings"}, nothing, &out, &no); err != nil || ran != "uninstall --app-ends-itself" {
		t.Errorf("%v %q %q", err, ran, no.String())
	}
	// Nothing of that is on this Mac.
	if !strings.HasSuffix(out.String(), `{"kept":[]}`+"\n") {
		t.Error(out.String())
	}
	// It runs as root, so nothing but these words means anything.
	for _, args := range []string{"on", "on iphone --agreed --yes", "on --agreed iphone", "off iphone --agreed", "on /etc", "add /tmp/iogrid.pkg", "add --from http://x", "join a-token", "iphone on", "-",
		"sizes /", "remove iphone", "remove --keep", "remove --keep iphone,", "remove --keep iphone,../x", "remove --forget --keep iphone", "remove --forget /"} {
		out.Reset()
		no.Reset()
		if err := parts(t.Context(), m, true, strings.Fields(args), nothing, &out, &no); !errors.Is(err, errUsage) || out.Len()+no.Len() > 0 {
			t.Errorf("%q: %v %q %q", args, err, out.String(), no.String())
		}
	}
}
