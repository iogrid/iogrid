package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// pretended hears how many samples there are, and in which language.
type pretended struct {
	begun, goOn chan struct{}
	last        float32
}

func (p *pretended) hear(ctx context.Context, samples []float32, language string) (*heard, error) {
	switch language {
	case "ru":
		return nil, errLanguage
	case "bad":
		return nil, errors.New("the model fails: no end")
	case "own":
		p.begun <- struct{}{}
		select {
		case <-p.goOn:
		case <-ctx.Done():
			p.begun <- struct{}{}
			return nil, ctx.Err()
		}
	}
	p.last = samples[len(samples)-1]
	end := float64(len(samples)) / rate
	return &heard{Language: language, Segments: []segment{{End: end, Text: "Good evening.", Words: []word{{" Good", 0, 0.5}, {" evening.", 0.5, end}}}}}, nil
}

func wav(samples ...int16) []byte {
	b := []byte(wavHead + "\x00\x00\x00\x00")
	for _, s := range samples {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	return b
}

func form(sound []byte, fields ...string) (contentType string, body io.Reader) {
	var b bytes.Buffer
	f := multipart.NewWriter(&b)
	for i := 0; i < len(fields); i += 2 {
		_ = f.WriteField(fields[i], fields[i+1])
	}
	part, _ := f.CreateFormFile("file", "sound.wav")
	_, _ = part.Write(sound)
	_ = f.Close()
	return f.FormDataContentType(), &b
}

func ask(t *testing.T, url string, sound []byte, fields ...string) (int, string) {
	t.Helper()
	contentType, body := form(sound, fields...)
	resp, err := http.Post(url+"/inference", contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestInference(t *testing.T) {
	p := &pretended{}
	s := httptest.NewServer(handler(p))
	defer s.Close()
	second := make([]int16, rate)
	second[rate-1] = -16384
	// The fields that ai-sound sends to whisper-server.
	status, body := ask(t, s.URL, wav(second...), "response_format", "verbose_json", "language", "en", "prompt", "Kubernetes",
		"temperature", "0", "split_on_word", "true", "max_len", "1000", "audio_ctx", "750")
	var got heard
	if err := json.Unmarshal([]byte(body), &got); err != nil || status != http.StatusOK {
		t.Fatalf("%d %s", status, body)
	}
	if got.Language != "en" || len(got.Segments) != 1 || got.Segments[0].End != 1 || got.Segments[0].Words[1] != (word{" evening.", 0.5, 1}) {
		t.Errorf("%+v", got)
	}
	if p.last != -0.5 {
		t.Errorf("the last sample is %v", p.last)
	}
	if _, body := ask(t, s.URL, wav(1), "language", "auto"); !strings.Contains(body, `"language":""`) {
		t.Errorf("auto: %s", body)
	}
	stereo := wav(1, 2)
	stereo[22] = 2
	for name, c := range map[string]struct {
		sound    []byte
		language string
		want     int
	}{
		"no sound":              {wav(), "en", http.StatusBadRequest},
		"nothing":               {nil, "en", http.StatusBadRequest},
		"two channels":          {stereo, "en", http.StatusBadRequest},
		"no code":               {wav(1), "../en", http.StatusBadRequest},
		"a language of others":  {wav(1), "ru", http.StatusUnprocessableEntity},
		"a model that has gone": {wav(1), "bad", http.StatusInternalServerError},
	} {
		if status, body := ask(t, s.URL, c.sound, "language", c.language); status != c.want {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
}

func TestOneAtATime(t *testing.T) {
	p := &pretended{begun: make(chan struct{}), goOn: make(chan struct{})}
	s := httptest.NewServer(handler(p))
	defer s.Close()
	ctx, leave := context.WithCancel(t.Context())
	contentType, body := form(wav(1), "language", "own")
	first, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/inference", body)
	first.Header.Set("Content-Type", contentType)
	go func() {
		if resp, err := http.DefaultClient.Do(first); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-p.begun
	second := make(chan int, 1)
	go func() {
		status, _ := ask(t, s.URL, wav(1), "language", "en")
		second <- status
	}()
	select {
	case <-second:
		t.Error("the second call did not wait")
	case <-time.After(200 * time.Millisecond):
	}
	// The first customer goes away: the model hears of it, and the second one has his turn.
	leave()
	<-p.begun
	if status := <-second; status != http.StatusOK {
		t.Errorf("the second call: %d", status)
	}
}
