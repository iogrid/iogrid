package ai

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// counted is what a tally has, without the hours and the times: "chat answered first whole".
func (t *Tally) counted() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	got := map[string]bool{}
	for s, n := range t.news {
		what, _, _ := strings.Cut(s.what, "_")
		got[string(s.kind)+" "+strings.Repeat(what+" ", int(n))] = true
	}
	return strings.Join(slices.Sorted(maps.Keys(got)), "")
}

func (w *world) counts(t *testing.T, want string) {
	t.Helper()
	w.settled()
	// The customer can have his answer a moment before it is counted.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && w.door.Tally.counted() != want; {
		time.Sleep(5 * time.Millisecond)
	}
	if got := w.door.Tally.counted(); got != want {
		t.Errorf("counted: %q, want %q", got, want)
	}
}

func TestHowTheCallsEndIsCounted(t *testing.T) {
	const all, whole = "chat answered chat first chat whole ", "chat answered chat whole "
	breaks := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	for name, c := range map[string]struct {
		model http.HandlerFunc
		set   func(*world)
		more  string
		want  string
	}{
		"a whole answer":            {model: answers, want: whole},
		"a stream":                  {model: streams, more: `,"stream":true`, want: all},
		"no computer is there":      {model: answers, set: func(w *world) { w.homes[0].gone = true }, want: "chat none "},
		"its model has just ended":  {model: answers, set: func(w *world) { w.homes[0].err = line.ErrNoRun }, want: "chat none "},
		"all are at work":           {model: answers, set: func(w *world) { w.homes[0].err = line.ErrBusy }, want: "chat busy "},
		"it takes too long":         {model: answers, set: func(w *world) { w.homes[0].err = context.DeadlineExceeded }, want: "chat late "},
		"the computer goes away":    {model: breaks, want: "chat broken "},
		"in the middle of a stream": {model: func(rw http.ResponseWriter, r *http.Request) { piece(rw, "half an "); breaks(rw, r) }, more: `,"stream":true`, want: "chat broken "},
		"no model's answer":         {model: func(rw http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(rw, "{}") }, want: "chat broken "},
		"the ledger is silent":      {model: answers, set: func(w *world) { w.refuse = errors.New("no answer") }, want: "chat broken "},
		"no room for it":            {model: answers, set: func(w *world) { w.door.bytes = 1 << 40 }, want: "chat busy "},
		// What says nothing about the service.
		"a wrong question": {model: answers, more: `,"n":2`},
		"no credit":        {model: answers, set: func(w *world) { w.refuse = &credit.Refusal{Code: credit.Insufficient} }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "gpt-oss-20b", c.model)
			w.door.Tally = NewTally(nil)
			if c.set != nil {
				c.set(w)
			}
			_, _ = io.ReadAll(w.ask(c.more).Body)
			w.counts(t, c.want)
			if name == "no room for it" {
				w.door.mu.Lock()
				w.door.bytes = 0
				w.door.mu.Unlock()
			}
		})
	}

	t.Run("two copies break, and it is one call", func(t *testing.T) {
		w := newWorld(t, "gpt-oss-20b", breaks, breaks)
		w.door.Tally = NewTally(nil)
		says(t, w.ask(""), http.StatusBadGateway, "model_failed")
		w.counts(t, "chat broken ")
	})
	t.Run("the customer goes away", func(t *testing.T) {
		w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			piece(rw, "word")
			<-r.Context().Done()
		})
		w.door.Tally = NewTally(nil)
		ctx, leave := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, w.url+"/v1/ai/chat/completions",
			strings.NewReader(`{"model":"gpt-oss-20b","stream":true,"messages":[{"role":"user","content":"x"}]}`))
		req.Header.Set("X-Iogrid-Api-Key", aKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = resp.Body.Read(make([]byte, 10))
		leave()
		_ = resp.Body.Close()
		w.counts(t, "chat left ")
	})
	t.Run("sound", func(t *testing.T) {
		w := newWorld(t, "whisper-large-v3-turbo", hears)
		w.door.Tally = NewTally(nil)
		body, contentType := form(plainSound(3), "model", "whisper-large-v3-turbo")
		_, _ = io.ReadAll(w.post("/v1/ai/audio/transcriptions", contentType, body).Body)
		w.counts(t, "transcription answered transcription whole ")

		const speech = `{"model":"piper","input":"x","voice":"norman"}`
		w = newWorld(t, "piper", func(rw http.ResponseWriter, _ *http.Request) { _, _ = rw.Write(make([]byte, 40<<10)) })
		w.door.Tally = NewTally(nil)
		_, _ = io.ReadAll(w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(speech)).Body)
		w.counts(t, "speech answered speech first speech whole ")

		w = newWorld(t, "piper", func(rw http.ResponseWriter, _ *http.Request) {
			_, _ = rw.Write(make([]byte, 40<<10))
			_ = http.NewResponseController(rw).Flush()
			panic(http.ErrAbortHandler)
		})
		w.door.Tally = NewTally(nil)
		_, _ = io.ReadAll(w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(speech)).Body)
		w.counts(t, "speech broken ")
	})
}

// The first word is the first one with something in it: many streams begin with a piece that only says who speaks.
func TestTheFirstWord(t *testing.T) {
	const wait = 700 * time.Millisecond
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(rw, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":null}}]}\n\n")
		_ = http.NewResponseController(rw).Flush()
		time.Sleep(wait)
		streams(rw, r)
	})
	w.door.Tally = NewTally(nil)
	_, _ = io.ReadAll(w.ask(`,"stream":true`).Body)
	w.counts(t, "chat answered chat first chat whole ")
	for s := range w.door.Tally.news {
		if s.what == "first_500" {
			t.Error("the piece that only says who speaks counts as the first word")
		}
	}
}

// A goal between two steps could not be told from what was counted.
func TestTheGoals(t *testing.T) {
	if !slices.IsSorted(steps) {
		t.Errorf("%v is not in order", steps)
	}
	seen := map[Kind]bool{}
	for _, g := range Goals {
		seen[Kind(g.Kind)] = true
		if !slices.Contains(steps, g.Whole) || g.First != 0 && !slices.Contains(steps, g.First) || g.Answered < 1 || g.Answered > 100 {
			t.Errorf("a goal that cannot be measured: %+v", g)
		}
	}
	for _, m := range Models {
		if !seen[m.Kind] {
			t.Errorf("no goal for %s", m.Kind)
		}
	}
	for took, want := range map[time.Duration]string{0: "500", 500 * time.Millisecond: "500", 501 * time.Millisecond: "1000", time.Hour: "600000"} {
		if got := step(took); got != want {
			t.Errorf("%s counts as %s, want %s", took, got, want)
		}
	}
}

func TestOnlyAServiceOfOursReadsTheSums(t *testing.T) {
	w := httptest.NewRecorder()
	NewTally(nil).Health("t")(w, httptest.NewRequest(http.MethodGet, "/internal/v1/ai/health", bytes.NewReader(nil)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("%d", w.Code)
	}
}
