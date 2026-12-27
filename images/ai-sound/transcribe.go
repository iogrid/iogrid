package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxSound = 26 << 20
	longest  = time.Hour // of one sound
	perSec   = 16000 * 2 // bytes of a second of what whisper wants: one channel, 16 kHz, 16 bits
)

// formats that ffmpeg may read. Others can name further files or addresses in themselves, and one customer
// must never get at the sound of another one.
const formats = "wav,mp3,mov,matroska,ogg,flac,aac,amr,aiff,caf,mpeg,mpegts"

// transcriber gives each call to one whisper-server, which does one at a time.
type transcriber struct {
	options
	free   chan *http.Client // one for each whisper-server
	failed chan error
}

func startTranscribe(ctx context.Context, o options) (engine, error) {
	t := &transcriber{options: o, free: make(chan *http.Client, o.atOnce), failed: make(chan error, o.atOnce)}
	for i := range o.atOnce {
		var port string
		network, address := "unix", filepath.Join(o.scratch, fmt.Sprintf("whisper-%d.sock", i))
		if !slices.Contains(o.engine, "{socket}") {
			var err error
			if port, err = freePort(); err != nil {
				return nil, err
			}
			network, address = "tcp", "127.0.0.1:"+port
		}
		args := make([]string, len(o.engine))
		for i, a := range o.engine {
			args[i] = strings.NewReplacer("{port}", port, "{socket}", address).Replace(a)
		}
		cmd := command(ctx, args[0], args[1:]...)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		ended := make(chan error, 1)
		go func() {
			err := fmt.Errorf("whisper has ended: %w", errors.Join(cmd.Wait(), ctx.Err()))
			ended <- err
			t.failed <- err
		}()
		server := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}}}
		if err := healthy(ctx, server, ended); err != nil {
			return nil, err
		}
		if err := t.warmUp(ctx, server); err != nil {
			return nil, err
		}
		t.free <- server
	}
	return t, nil
}

// warmUp writes down a sound of ours. The first call makes the program ready for the graphics chip, and that
// takes much longer than a call.
func (t *transcriber) warmUp(ctx context.Context, server *http.Client) error {
	if t.warm == "" {
		return nil
	}
	sound, err := os.ReadFile(t.warm)
	if err != nil {
		return err
	}
	pcm, err := t.plain(ctx, sound)
	if err != nil {
		return err
	}
	a, err := t.hear(ctx, server, &asked{language: "en", temperature: "0"}, pcm)
	if err == nil && a.Text == "" {
		err = errors.New("the model hears nothing")
	}
	return err
}

func (t *transcriber) Failed() <-chan error { return t.failed }

// command is a program that ends with this one. What it prints is thrown away.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

func freePort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), nil
}

// healthy waits until the model is loaded, which takes a while from a slow disk.
func healthy(ctx context.Context, server *http.Client, ended <-chan error) error {
	for {
		if resp, err := server.Get("http://whisper/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case err := <-ended:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// asked is a call: the fields that count, and the sound.
type asked struct {
	language, prompt, temperature string
	sound                         []byte
}

func (t *transcriber) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/transcriptions" {
		refuse(w, http.StatusNotFound, "There is nothing here.")
		return
	}
	q, err := readForm(r)
	if err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), t.timeout)
	defer cancel()
	var server *http.Client
	select {
	case server = <-t.free:
		defer func() { t.free <- server }()
	case <-ctx.Done():
		return
	}
	pcm, err := t.plain(ctx, q.sound)
	if err != nil {
		failed(w, "The sound could not be read here.", err)
		return
	}
	if len(pcm) < perSec/10 {
		refuse(w, http.StatusBadRequest, "The file has no sound that this model can read.")
		return
	}
	if len(pcm) > int(longest/time.Second)*perSec {
		refuse(w, http.StatusBadRequest, "A sound may be one hour long. Please send it in parts.")
		return
	}
	a, err := t.hear(ctx, server, q, pcm)
	if err != nil {
		if r.Context().Err() == nil {
			failed(w, "The sound could not be written down.", err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

func readForm(r *http.Request) (*asked, error) {
	form, err := r.MultipartReader()
	if err != nil {
		return nil, errors.New("The body must be multipart/form-data.") //nolint:staticcheck // it is for people
	}
	q := &asked{language: "auto", temperature: "0"}
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			return q, nil
		}
		if err != nil {
			return nil, errors.New("The body cannot be read.") //nolint:staticcheck // it is for people
		}
		value, err := io.ReadAll(io.LimitReader(part, maxSound+1))
		if err != nil || len(value) > maxSound {
			return nil, errors.New("The body is too large, or broke off.") //nolint:staticcheck // it is for people
		}
		switch part.FormName() {
		case "file":
			q.sound = value
		case "language":
			q.language = string(value)
		case "prompt":
			q.prompt = string(value)
		case "temperature":
			q.temperature = string(value)
		}
	}
}

// plain makes 16 kHz out of any sound. No error and no sound: the file is none.
func (t *transcriber) plain(ctx context.Context, sound []byte) ([]byte, error) {
	dir, err := os.MkdirTemp(t.scratch, "sound-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "in") // and not a pipe: some forms have their list of contents at the end
	if err := os.WriteFile(file, sound, 0o600); err != nil {
		return nil, err
	}
	cmd := command(ctx, t.ffmpeg, "-nostdin", "-v", "quiet", "-protocol_whitelist", "file", "-format_whitelist", formats,
		"-i", "file:"+file, "-map", "0:a:0", "-t", strconv.Itoa(int(longest/time.Second)+1), "-ac", "1", "-ar", "16000", "-f", "s16le", "-protocol_whitelist", "pipe", "pipe:1")
	out, err := cmd.Output()
	if no := (*exec.ExitError)(nil); err != nil && !errors.As(err, &no) {
		return nil, err
	}
	return out, ctx.Err()
}

// answer has OpenAI's form, with the words at its top.
type answer struct {
	Task     string    `json:"task"`
	Language string    `json:"language"`
	Duration float64   `json:"duration"`
	Text     string    `json:"text"`
	Words    []word    `json:"words"`
	Segments []segment `json:"segments"`
}

type word struct {
	Word  string  `json:"word"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

type segment struct {
	ID         int     `json:"id"`
	Start      float64 `json:"start"`
	End        float64 `json:"end"`
	Text       string  `json:"text"`
	AvgLogprob float64 `json:"avg_logprob"`
	NoSpeech   float64 `json:"no_speech_prob"`
}

// hear asks whisper-server.
func (t *transcriber) hear(ctx context.Context, server *http.Client, q *asked, pcm []byte) (*answer, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, f := range [][2]string{{"response_format", "verbose_json"}, {"language", q.language}, {"prompt", q.prompt}, {"temperature", q.temperature},
		{"no_language_probabilities", "true"}, {"split_on_word", "true"}, {"max_len", "1000"}} {
		_ = form.WriteField(f[0], f[1]) // a buffer takes everything
	}
	if n := window(pcm); t.fit && n > 0 {
		_ = form.WriteField("audio_ctx", strconv.Itoa(n))
	}
	part, _ := form.CreateFormFile("file", "sound.wav")
	_, _ = part.Write(wavHead(16000, len(pcm)))
	_, _ = part.Write(pcm)
	_ = form.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://whisper/inference", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := server.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("whisper answers %d", resp.StatusCode)
	}
	var said struct {
		Language string `json:"language"`
		Segments []struct {
			segment
			Words []word `json:"words"` // rather pieces of words
		} `json:"segments"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&said); err != nil {
		return nil, err
	}
	a := &answer{Task: "transcribe", Language: said.Language, Duration: float64(len(pcm)) / perSec, Words: []word{}, Segments: []segment{}}
	var text strings.Builder
	for _, s := range said.Segments {
		text.WriteString(s.Text)
		a.Segments = append(a.Segments, s.segment)
		a.Words = join(a.Words, s.Words)
	}
	a.Text = strings.TrimSpace(text.String())
	return a, nil
}

// window is how much whisper has to listen to, in fiftieths of a second, or 0 for the usual 30 seconds. It is
// less only for a sound that ends in half a second of silence: without that the model goes on where nobody
// speaks. The rule was measured with the answers of voice interviews.
func window(pcm []byte) int {
	const loud = 330 // a hundredth of the most
	tail := pcm[max(len(pcm)-perSec/2, 0):]
	for i := 0; i+1 < len(tail); i += 2 {
		if v := int16(binary.LittleEndian.Uint16(tail[i:])); v > loud || v < -loud {
			return 0
		}
	}
	seconds := len(pcm) / perSec
	if seconds+3 >= 30 {
		return 0
	}
	return 50 * max(15, seconds+3)
}

// join makes words of the pieces of a segment. A piece with a space before it begins a word; without one it
// belongs to the word before, except in the scripts that write no spaces.
func join(words, pieces []word) []word {
	for i, p := range pieces {
		text := strings.TrimSpace(p.Word)
		if text == "" {
			continue
		}
		first, _ := utf8.DecodeRuneInString(text)
		starts := i == 0 || len(words) == 0 || strings.HasPrefix(p.Word, " ") ||
			unicode.In(first, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
		if starts {
			words = append(words, word{text, p.Start, p.End})
			continue
		}
		last := &words[len(words)-1]
		last.Word += text
		last.End = max(last.End, p.End)
	}
	return words
}

// wavHead is what stands before size bytes of plain sound with one channel and 16 bits. A size below 0 is one
// that nobody knows yet.
func wavHead(rate, size int) []byte {
	riff, data := uint32(size+36), uint32(size)
	if size < 0 {
		riff, data = 0xffffffff, 0xffffffff
	}
	h := []byte("RIFF....WAVEfmt ")
	binary.LittleEndian.PutUint32(h[4:], riff)
	h = binary.LittleEndian.AppendUint32(h, 16)
	for _, v := range []uint16{1, 1} {
		h = binary.LittleEndian.AppendUint16(h, v)
	}
	h = binary.LittleEndian.AppendUint32(h, uint32(rate))
	h = binary.LittleEndian.AppendUint32(h, uint32(rate*2))
	h = binary.LittleEndian.AppendUint16(h, 2)
	h = binary.LittleEndian.AppendUint16(h, 16)
	h = append(h, "data"...)
	return binary.LittleEndian.AppendUint32(h, data)
}
