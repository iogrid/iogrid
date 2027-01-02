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
	if err := parts(t.Context(), m, false, nil, &out, &no); err != nil || no.Len() > 0 || strings.Count(out.String(), "\n") != 1 {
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
	} {
		out.Reset()
		no.Reset()
		if err := parts(t.Context(), m, false, strings.Fields(args), &out, &no); !errors.Is(err, errSaid) || out.Len() > 0 || no.String() != want+"\n" {
			t.Errorf("%q: %v %q %q", args, err, out.String(), no.String())
		}
	}
	// It runs as root, so nothing but these words means anything.
	for _, args := range []string{"on", "on iphone --agreed --yes", "on --agreed iphone", "off iphone --agreed", "on /etc", "add /tmp/iogrid.pkg", "add --from http://x", "iphone on", "-"} {
		out.Reset()
		no.Reset()
		if err := parts(t.Context(), m, true, strings.Fields(args), &out, &no); !errors.Is(err, errUsage) || out.Len()+no.Len() > 0 {
			t.Errorf("%q: %v %q %q", args, err, out.String(), no.String())
		}
	}
}
