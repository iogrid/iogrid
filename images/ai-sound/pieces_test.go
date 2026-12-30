package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const longest = 35 * perSec

func hush(seconds float64) []byte { return make([]byte, int(seconds*100)*perStep) }

// talk is a voice that says words of 0.4 seconds with 0.1 between them, and makes a pause of half a second where one of the
// pauses begins.
func talk(seconds float64, pauses ...float64) []byte {
	pcm := tone(16000, seconds)
	for at := 0.4; at < seconds; at += 0.5 {
		copy(pcm[int(at*100)*perStep:], hush(0.1))
	}
	for _, at := range pauses {
		copy(pcm[int(at*100)*perStep:], hush(0.5))
	}
	return pcm
}

func lengths(all [][]byte) []float64 {
	var got []float64
	for _, p := range all {
		got = append(got, math.Round(float64(len(p))/perSec*100)/100)
	}
	return got
}

func TestPieces(t *testing.T) {
	for name, c := range map[string]struct {
		sound []byte
		want  []float64
	}{
		"one that it hears at once":       {talk(35), []float64{35}},
		"a hundredth more, and a rest":    {append(talk(34, 16.1), hush(1.01)...), []float64{16.35, 18.66}},
		"two of about the same length":    {talk(45, 20.1, 34), []float64{20.35, 24.65}},
		"the first pause is far away":     {talk(66, 8, 27.1, 45.1), []float64{27.35, 18, 20.65}},
		"nobody speaks in the second one": {append(talk(20), hush(20)...), []float64{20.25, 19.75}},
		"no sound in it":                  {hush(40), []float64{20, 20}},
	} {
		all := pieces(c.sound, longest)
		if got := lengths(all); !slices.EqualFunc(got, c.want, func(a, b float64) bool { return math.Abs(a-b) < 0.21 }) {
			t.Errorf("%s: %v, not %v", name, got, c.want)
		}
		if !bytes.Equal(bytes.Join(all, nil), c.sound) {
			t.Errorf("%s: something is lost or doubled", name)
		}
	}
	// Whatever its length: none too long, none too short, and no cut in a word.
	all := talk(151)
	for seconds := 35.5; seconds < 151; seconds += 0.5 {
		all := pieces(all[:int(seconds*100)*perStep], longest)
		for i, p := range all {
			if len(p) > longest || len(p) < 12*perSec {
				t.Errorf("%g seconds become %v", seconds, lengths(all))
			}
			if i > 0 && !nobody(p[:perSec/50]) {
				t.Errorf("%g seconds: %v is cut in a word", seconds, lengths(all))
			}
		}
	}
	// With the noise of a room there is no silence, and the pause is found all the same.
	pcm := talk(40, 21.3)
	for i := 0; i+1 < len(pcm); i += 2 {
		pcm[i] ^= byte(i * 7 >> 3)
	}
	if got := lengths(pieces(pcm, longest)); math.Abs(got[0]-21.55) > 0.21 {
		t.Errorf("with noise: %v", got)
	}
}

func TestNobody(t *testing.T) {
	soft := hush(1)
	for i := perSec / 2; i < perSec; i += 2 {
		binary.LittleEndian.PutUint16(soft[i:], uint16(int16(20*math.Sin(float64(i))))) // in one half of it
	}
	for name, c := range map[string]struct {
		sound []byte
		want  bool
	}{"nothing": {nil, true}, "silence": {hush(1), true}, "a voice": {tone(16000, 1), false}, "a very soft one": {soft, false}} {
		if got := nobody(c.sound); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestHearsAtOnce(t *testing.T) {
	for engine, want := range map[string]time.Duration{
		"/pack/bin/transcribe-server --model whisper-server": 35 * time.Second,
		"transcribe-server": 35 * time.Second,
		"/pack/bin/whisper-server --model transcribe-server":       30 * time.Second,
		"/pack/bin/whisper-server --model m --vad --vad-model bin": 0,
		"/pack/bin/another --model whisper-server":                 0,
	} {
		if got := hearsAtOnce(strings.Fields(engine)); got != want {
			t.Errorf("%s: %s", engine, got)
		}
	}
}

func TestTranscribeInPieces(t *testing.T) {
	o := pretended(t)
	o.engine = append(o.engine, "pretend-whisper", "{socket}")
	o.atOnce, o.longest, o.piece = 1, 2*time.Minute, 35*time.Second
	url, _ := opened(t, startTranscribe, o)
	said := func(pcm []byte) (a answer) {
		status, body := hear(t, url, append(wavHead(16000, len(pcm)), pcm...), "language", "en")
		if err := json.Unmarshal([]byte(body), &a); err != nil || status != http.StatusOK {
			t.Fatalf("%d %s", status, body)
		}
		return a
	}
	// Somebody speaks, then nobody does for 35 seconds, and then somebody does again: the piece in the middle never comes
	// to the model, and the times go on over it.
	pcm := slices.Concat(talk(25), hush(35), talk(20))
	all := pieces(pcm, longest)
	a := said(pcm)
	if len(all) != 3 || strings.Count(a.Text, "waterfall") != 2 || !strings.Contains(a.Text, "火 It is ") {
		t.Fatalf("%v: %q", lengths(all), a.Text)
	}
	from := float64(len(all[0])+len(all[1])) / perSec
	if a.Duration != 80 || a.Language != "en" || len(a.Segments) != 4 || len(a.Words) != 12 {
		t.Fatalf("%+v", a)
	}
	if s := a.Segments[2]; s.ID != 2 || s.Start != from || s.End != from+1.5 {
		t.Errorf("the second piece begins at %g: %+v", from, s)
	}
	if w := a.Words[6]; w != (word{"It", from, from + 0.5}) {
		t.Errorf("its first word is %+v", w)
	}
	if a := said(hush(3)); a.Text != "" || a.Duration != 3 || a.Words == nil || a.Segments == nil {
		t.Errorf("nobody has spoken: %+v", a)
	}
	// Its refusal is still one for the customer.
	pcm = append(wavHead(16000, 80*perSec), talk(80)...)
	if status, body := hear(t, url, pcm, "language", "xx"); status != http.StatusBadRequest {
		t.Errorf("%d %s", status, body)
	}
}

func TestAdd(t *testing.T) {
	for _, c := range [][3]string{{"It is ready.", "Now we go.", "It is ready. Now we go."}, {"", "Now.", "Now."}, {"It is ready.", "", "It is ready."}, {"水が。", "火だ。", "水が。火だ。"}} {
		a := &answer{Text: c[0]}
		if a.add(&answer{Text: c[1], Language: "ja"}, 1); a.Text != c[2] || a.Language != "ja" {
			t.Errorf("%q, not %q (%s)", a.Text, c[2], a.Language)
		}
	}
}
