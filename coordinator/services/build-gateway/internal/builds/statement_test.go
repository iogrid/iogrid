package builds_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// macSigned is what the program on a Mac signs, and macSignedFailure what it signs of a build
// that has failed; its own tests compare the same file.
func macSigned(t *testing.T) *builds.Envelope        { return macSample(t, "git") }
func macSignedFailure(t *testing.T) *builds.Envelope { return macSample(t, "failed") }

func macSample(t *testing.T, name string) *builds.Envelope {
	t.Helper()
	raw, err := os.ReadFile("../../../../../daemon/crates/workload-ios/testdata/statements.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples map[string]json.RawMessage
	var e *builds.Envelope
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(samples[name], &e); err != nil || e == nil {
		t.Fatalf("no sample %s: %v", name, err)
	}
	return e
}

// about returns e, said about these files (name, content, and once more) of an attempt.
func about(t *testing.T, e *builds.Envelope, id, attempt string, files ...string) *builds.Envelope {
	t.Helper()
	var st map[string]any
	if err := json.Unmarshal(e.Payload, &st); err != nil {
		t.Fatal(err)
	}
	subject := []any{}
	for i := 0; i < len(files); i += 2 {
		subject = append(subject, map[string]any{"name": files[i], "digest": map[string]any{"sha256": sumOf(files[i+1])},
			"annotations": map[string]any{"size": len(files[i+1])}})
	}
	st["subject"] = subject
	st["predicate"].(map[string]any)["runDetails"].(map[string]any)["metadata"].(map[string]any)["invocationId"] = id + "/" + attempt
	payload, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return &builds.Envelope{PayloadType: e.PayloadType, Payload: payload, Signatures: slices.Clone(e.Signatures)}
}

func (e *restartEnv) state(id string, st *builds.Envelope, round int) error {
	from := builds.Origin{Round: round, ProviderID: fmt.Sprint("mac-", round+1), AttemptID: fmt.Sprint("attempt-", round+1)}
	return e.gateway().PutStatement(bg, id, from, st)
}

func TestStatement_IsAboutWhatIsHere(t *testing.T) {
	sample := macSigned(t)
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	for _, f := range [][2]string{{"App.txt", "the app"}, {"Log.txt", "the log"}} {
		if err := e.result(b.ID, f[0], f[1], 0); err != nil {
			t.Fatal(err)
		}
	}
	right := func() *builds.Envelope {
		return about(t, sample, b.ID, "attempt-1", "App.txt", "the app", "Log.txt", "the log")
	}
	// said is the right one, but for this in its text.
	said := func(old, with string) *builds.Envelope {
		if !strings.Contains(string(right().Payload), old) {
			t.Fatalf("no %s in %s", old, right().Payload)
		}
		return &builds.Envelope{PayloadType: sample.PayloadType, Signatures: sample.Signatures,
			Payload: []byte(strings.Replace(string(right().Payload), old, with, 1))}
	}
	for name, st := range map[string]*builds.Envelope{
		"another build":       about(t, sample, "b-2", "attempt-1", "App.txt", "the app", "Log.txt", "the log"),
		"another attempt":     about(t, sample, b.ID, "attempt-2", "App.txt", "the app", "Log.txt", "the log"),
		"another file":        about(t, sample, b.ID, "attempt-1", "App.txt", "the App", "Log.txt", "the log"),
		"another name":        about(t, sample, b.ID, "attempt-1", "App.txt", "the app", "log.txt", "the log"),
		"a file less":         about(t, sample, b.ID, "attempt-1", "App.txt", "the app"),
		"a file more":         about(t, sample, b.ID, "attempt-1", "App.txt", "the app", "Log.txt", "the log", "X", "x"),
		"a file twice":        about(t, sample, b.ID, "attempt-1", "App.txt", "the app", "App.txt", "the app", "Log.txt", "the log"),
		"another size":        said(`"size":7`, `"size":8`),
		"another provenance":  said("slsa.dev/provenance/v1", "slsa.dev/provenance/v0.2"),
		"another kind":        said("in-toto.io/Statement/v1", "in-toto.io/Statement/v0.1"),
		"two signatures":      {PayloadType: sample.PayloadType, Payload: right().Payload, Signatures: append(sample.Signatures, sample.Signatures...)},
		"another type":        {PayloadType: "text/plain", Payload: right().Payload, Signatures: sample.Signatures},
		"no statement":        {PayloadType: sample.PayloadType, Payload: []byte(`{}`), Signatures: sample.Signatures},
		"nothing":             {},
		"no signature":        {PayloadType: sample.PayloadType, Payload: right().Payload},
		"a part of it":        {PayloadType: sample.PayloadType, Payload: right().Payload, Signatures: []builds.Signature{{KeyID: sample.Signatures[0].KeyID, Sig: []byte("x")}}},
		"a text for a finger": {PayloadType: sample.PayloadType, Payload: right().Payload, Signatures: []builds.Signature{{KeyID: "me", Sig: sample.Signatures[0].Sig}}},
	} {
		var ve *builds.ErrValidation
		if err := e.state(b.ID, st, 0); !errors.As(err, &ve) || ve.Field != "statement" || e.stored(t, b.ID).Statement != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// It speaks for itself, but the files are not from it.
	other := about(t, sample, b.ID, "attempt-2", "App.txt", "the app", "Log.txt", "the log")
	var ve *builds.ErrValidation
	if err := e.state(b.ID, other, 1); !errors.As(err, &ve) || !strings.Contains(ve.Message, "is another one here") {
		t.Errorf("the files of another attempt: %v", err)
	}
	want := right()
	for range 2 { // the answer got lost, and the Mac sends it again
		if err := e.state(b.ID, want, 0); err != nil {
			t.Fatal(err)
		}
	}
	got := e.stored(t, b.ID).Statement
	if got == nil || string(got.Payload) != string(want.Payload) || got.PayloadType != want.PayloadType ||
		len(got.Signatures) != 1 || string(got.Signatures[0].Sig) != string(sample.Signatures[0].Sig) {
		t.Fatalf("stored: %+v", got)
	}
	// Lists do not read it.
	list, err := e.gateway().List(bg, builds.ListFilter{WorkspaceID: "ws-1"})
	if err != nil || len(list) != 1 || list[0].Statement != nil {
		t.Fatalf("list: %+v, %v", list, err)
	}
	if open, err := e.store.ListOpen(bg); err != nil || len(open) != 1 || open[0].Statement != nil {
		t.Fatalf("open: %+v, %v", open, err)
	}
	// A list does not take it away, and another file does.
	if e.report(t, b.ID, builds.StatusRunning, 0); e.stored(t, b.ID).Statement == nil {
		t.Fatal("the statement is gone")
	}
	if err := e.result(b.ID, "App.txt", "the App", 0); err != nil {
		t.Fatal(err)
	}
	if e.stored(t, b.ID).Statement != nil {
		t.Fatal("the statement is about a file that was replaced")
	}
	last := about(t, sample, b.ID, "attempt-1", "App.txt", "the App", "Log.txt", "the log")
	if err := e.state(b.ID, last, 0); err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusSucceeded, 0)
	if err := e.state(b.ID, last, 0); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("after the end: %v", err)
	}
	if e.stored(t, b.ID).Statement == nil {
		t.Fatal("the end took the statement away")
	}
	e.clock.Advance(4 * 24 * time.Hour)
	if old, err := e.store.ListExpired(bg, e.clock.Now(), 10); err != nil || len(old) != 1 || old[0].Statement != nil {
		t.Fatalf("expired: %+v, %v", old, err)
	}
	if err := e.gateway().Purge(bg); err != nil || e.stored(t, b.ID).Statement != nil {
		t.Fatalf("the statement stays longer than the files: %v", err)
	}
}

// The build began anew on another Mac: what the first one says is about nothing.
func TestStatement_OfTheFirstMac(t *testing.T) {
	sample := macSigned(t)
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: e.clock.Now()})
	e.report(t, b.ID, builds.StatusRunning, 0)
	first := about(t, sample, b.ID, "attempt-1", "App.txt", "the app")
	if err := errors.Join(e.result(b.ID, "App.txt", "the app", 0), e.state(b.ID, first, 0)); err != nil {
		t.Fatal(err)
	}
	e.disp.SetState(b.ID, workloadclient.State{Status: "queued", GivenBack: 1})
	if got := e.reconcile(t, b.ID); got.Statement != nil {
		t.Fatal("the statement of the first Mac is still there")
	}
	if err := e.state(b.ID, first, 0); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("the first Mac: %v", err)
	}
}
