package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// scripted is an engine that says each sentence as long as it stands there: for each time that it is asked, the part of
// the usual time after which it stops. The last one goes on for ever. Its sound is the number of the sentence, times ten
// and with the number of the attempt, as every sample, and it comes in pieces of a tenth of a second.
type scripted struct {
	parts map[string][]float64
	asked map[string]int
	order []string
	// between is called before each piece.
	between func(sentence string, attempt, piece int)
}

const scriptedRate, scriptedPace = 8000, 0.07

func (e *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Input string `json:"input"`
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	if e.asked[q.Input] == 0 {
		e.order = append(e.order, q.Input)
	}
	e.asked[q.Input]++
	attempt, part := e.asked[q.Input], 1.0
	if parts := e.parts[q.Input]; len(parts) > 0 {
		part = parts[min(attempt, len(parts))-1]
	}
	value := 10*(1+slices.Index(e.order, q.Input)) + attempt
	sound := bytes.Repeat([]byte{byte(value), byte(value >> 8)}, int(part*scriptedPace*letters(q.Input)*scriptedRate))
	for i := 0; len(sound) > 0; i++ {
		if e.between != nil {
			e.between(q.Input, attempt, i)
		}
		n := min(len(sound), 2*scriptedRate/10)
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"speech.audio.delta\",\"audio\":%q}\n\n", base64.StdEncoding.EncodeToString(sound[:n]))
		_ = http.NewResponseController(w).Flush()
		sound = sound[n:]
	}
	_, _ = fmt.Fprint(w, "data: {\"type\":\"speech.audio.done\"}\n\ndata: [DONE]\n\n")
}

// voice is one that has said its first sentence.
func (e *scripted) voice(t *testing.T) *spoken {
	t.Helper()
	e.asked = map[string]int{}
	server := httptest.NewServer(e)
	t.Cleanup(server.Close)
	s := &spoken{options{rate: scriptedRate}, &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}}, map[string]float64{}}
	if err := s.say(t.Context(), "a", firstSentence, 1, func(int, []byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	return s
}

// heard says what was heard: the number of the sentence and of the attempt, and the seconds of it. 0 is silence.
func heard(sound []byte) string {
	var all []string
	last, n := -1, 0
	for i := 0; i <= len(sound); i += 2 {
		v := -1
		if i < len(sound) {
			v = int(int16(binary.LittleEndian.Uint16(sound[i:])))
		}
		if v != last {
			// The five milliseconds in which a voice goes to silence are none of its own.
			if n > scriptedRate/200 {
				all = append(all, fmt.Sprintf("%d:%.1f", last, float64(n)/scriptedRate))
			}
			last, n = v, 0
		}
		n++
	}
	return strings.Join(all, " ")
}

const (
	one   = "The first agent has finished the page."                  // 2.6 s
	two   = "The second one is still at work on it, and it is slow."  // 3.6 s
	three = "All of them will be ready this evening, and not before." // 3.7 s
)

func TestToTheEnd(t *testing.T) {
	for name, test := range map[string]struct {
		parts map[string][]float64
		text  string
		want  string // empty is an error
	}{
		"as it was": {
			parts: nil,
			text:  one + " " + two,
			want:  "21:2.6 0:0.3 31:3.6 0:0.3",
		},
		"another sentence stops in the middle, and nobody hears it": {
			parts: map[string][]float64{two: {0.5, 1}},
			text:  one + " " + two + "\n" + three,
			want:  "21:2.6 0:0.3 32:3.6 0:0.3 41:3.7 0:0.3",
		},
		"it stops twice": {
			parts: map[string][]float64{two: {0.5, 0.2, 1}},
			text:  one + " " + two,
			want:  "21:2.6 0:0.3 33:3.6 0:0.3",
		},
		"the first sentence stops, and he has heard some of it": {
			parts: map[string][]float64{one: {0.6, 1}},
			text:  one + " " + two,
			want:  "21:1.6 0:0.3 22:2.6 0:0.3 31:3.6 0:0.3",
		},
		"a sentence that is always short is whole": {
			parts: map[string][]float64{two: {0.6, 0.65}},
			text:  one + " " + two,
			want:  "21:2.6 0:0.3 32:2.4 0:0.3",
		},
		"and nobody hears it twice": {
			parts: map[string][]float64{one: {0.6, 0.65}},
			text:  one + " " + two,
			want:  "21:1.6 0:0.3 31:3.6 0:0.3",
		},
		"the first sentence stops, and then even earlier, and then not": {
			parts: map[string][]float64{one: {0.6, 0.3, 1}},
			text:  one,
			want:  "21:1.6 0:0.3 23:2.6 0:0.3",
		},
		"it stops twice at the same place, much too early": {
			parts: map[string][]float64{two: {0.3, 0.3, 1}},
			text:  one + " " + two,
			want:  "21:2.6 0:0.3 33:3.6 0:0.3",
		},
		"a voice that leaves out most of a sentence each time": {
			parts: map[string][]float64{two: {0.3, 0.33, 0.31}},
			text:  one + " " + two,
			want:  "21:2.6 0:0.3 33:1.1 0:0.3",
		},
		"and nobody hears that twice either": {
			parts: map[string][]float64{one: {0.3, 0.33, 0.31}},
			text:  one,
			want:  "21:0.8 0:0.3",
		},
		"it always stops much too early, and twice at the same place": {
			parts: map[string][]float64{two: {0.2, 0.33, 0.31}},
			text:  one + " " + two,
		},
		"it always stops somewhere else": {
			parts: map[string][]float64{two: {0.7, 0.2, 0.45}},
			text:  one + " " + two + " " + three,
			want:  "",
		},
		"the first one always stops somewhere else": {
			parts: map[string][]float64{one: {0.2, 0.35, 0.6}},
			text:  one,
			want:  "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var sound []byte
			err := (&scripted{parts: test.parts}).voice(t).say(t.Context(), "a", test.text, 1, func(_ int, piece []byte) error { sound = append(sound, piece...); return nil })
			if test.want == "" {
				if err == nil {
					t.Errorf("half an answer has a good end: %s", heard(sound))
				}
				return
			}
			if got := heard(sound); err != nil || got != test.want {
				t.Errorf("he hears %s, want %s; %v", got, test.want, err)
			}
		})
	}
}

// A voice whose first sentence was cut off is not taken for a very fast one.
func TestFirstSentenceStops(t *testing.T) {
	s := (&scripted{parts: map[string][]float64{firstSentence: {0.1}, one: {0.4, 1}}}).voice(t)
	var sound []byte
	err := s.say(t.Context(), "a", one, 1, func(_ int, piece []byte) error { sound = append(sound, piece...); return nil })
	if got, want := heard(sound), "21:1.0 0:0.3 22:2.6 0:0.3"; err != nil || got != want {
		t.Errorf("he hears %s, want %s; %v", got, want, err)
	}
}

// The first sound comes at once, and he never runs dry while there is a sound, but of a sentence that may still break off
// he gets no more than that.
func TestNobodyWaitsForTheEnd(t *testing.T) {
	var got atomic.Int64
	var given []int // tenths of a second that he had when the engine made a tenth of the sentence
	var began, ended time.Time
	e := &scripted{}
	s := e.voice(t)
	say := func(speed float64, slow time.Duration) {
		got.Store(0)
		given, began = nil, time.Now()
		e.between = func(string, int, int) {
			time.Sleep(slow)
			given, ended = append(given, int(got.Load())/(2*scriptedRate/10)), time.Now()
		}
		if err := s.say(t.Context(), "a", three, speed, func(_ int, piece []byte) error { got.Add(int64(len(piece))); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	say(1, 10*time.Millisecond)
	if given[2] < 1 {
		t.Errorf("the first tenth of a second waits: %v", given)
	}
	if most := given[len(given)-1]; most < 19 || most > 21+int(10*ended.Sub(began).Seconds()) {
		t.Errorf("he has %d tenths of a second before it is known that the sentence is whole", most)
	}
	// He hears it four times as fast, so he needs more of it.
	say(4, 10*time.Millisecond)
	if most := given[len(given)-1]; most < len(given)-3 {
		t.Errorf("at four times the speed he has only %d of %d tenths of a second", most, len(given))
	}
	// An engine that is no faster than he hears is heard as it speaks.
	say(2, 50*time.Millisecond)
	for i, n := range given {
		if n < i-2 {
			t.Fatalf("a slow engine has made %d tenths, and he has %d", i, n)
		}
	}
}

// An engine gives a whole second at once. Who hears slowly needs less of it.
func TestNeeds(t *testing.T) {
	for _, speed := range []float64{0.25, 1, 4} {
		l := &listener{hear: func(int, []byte) error { return nil }, rate: scriptedRate, speed: speed}
		enough := int(2 * ahead.Seconds() * speed * scriptedRate)
		if n := l.needs(); n != enough {
			t.Errorf("at speed %v he needs %d bytes, want %d", speed, n, enough)
		}
		if _ = l.give(make([]byte, 2*enough)); l.needs() != 0 {
			t.Errorf("at speed %v he has twice as much as he needs, and needs %d bytes", speed, l.needs())
		}
	}
}

// A caller hears of an answer without its end by a broken stream, or by an error when nothing was sent.
func TestNoGoodEndWithoutTheEnd(t *testing.T) {
	s := (&scripted{parts: map[string][]float64{two: {0.7, 0.2, 0.45}}}).voice(t)
	o := pretended(t)
	o.timeout = time.Minute
	free := make(chan talker, 1)
	free <- s
	server := httptest.NewServer(&speaker{options: o, free: map[string]chan talker{"a": free}})
	defer server.Close()
	if status, sound, err := speak(t, server.URL, `{"input":"`+one+`","voice":"a","response_format":"wav"}`); status != http.StatusOK || err != nil || len(sound) == 0 {
		t.Errorf("a whole one: %d, %d bytes, %v", status, len(sound), err)
	}
	if status, sound, err := speak(t, server.URL, `{"input":"`+one+" "+two+`","voice":"a","response_format":"wav"}`); status == http.StatusOK && err == nil {
		t.Errorf("half an answer is taken for a whole one: %d bytes", len(sound))
	}
}

func TestLetters(t *testing.T) {
	// How it is said, without its commas and hyphens, is never much shorter than what is counted.
	for text, said := range map[string]string{
		"It is 9:05, or 15:13.":      "It is nine oh five or fifteen thirteen",
		"Version 2.0.1 costs $3.75.": "Version two point zero point one costs three dollars and seventy five cents",
		"1,250 files, 60% of 4,000":  "one thousand two hundred fifty files sixty percent of four thousand",
		"I have opened request 1096": "I have opened request one thousand ninety six",
	} {
		if n := letters(text); n > 1.1*float64(len(said)) || n < 0.6*float64(len(said)) {
			t.Errorf("%q: %v, and it is said in %d", text, n, len(said))
		}
	}
	if letters("...") != 1 {
		t.Error("a text without letters is none")
	}
}
