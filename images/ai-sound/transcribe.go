package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxSound = 26 << 20
	perSec   = 16000 * 2 // bytes of a second of what whisper wants: one channel, 16 kHz, 16 bits
	// maxPrompt is more than any model takes of the words before.
	maxPrompt = 8 << 10
)

// aLanguage is a code, or auto.
var aLanguage = regexp.MustCompile(`^([a-z]{2,3}|auto)$`)

// formats that ffmpeg may read. Others can name further files or addresses in themselves, and one customer
// must never get at the sound of another one.
const formats = "wav,mp3,mov,matroska,ogg,flac,aac,amr,aiff,caf,mpeg,mpegts"

// errLanguage is the only refusal of a program behind that is for the customer.
var errLanguage = errors.New("This model does not know the language.") //nolint:staticcheck // it is for people

// transcriber gives each call to one whisper-server, which does one at a time, or to one transcribe-server
// (images/ai-mac), which takes the same call and leaves out what only whisper has: the words before among them.
type transcriber struct {
	options
	free   chan *http.Client // one for each whisper-server
	failed chan error
}

func startTranscribe(ctx context.Context, o options) (engine, error) {
	t := &transcriber{options: o, free: make(chan *http.Client, o.atOnce), failed: make(chan error, o.atOnce)}
	for i := range o.atOnce {
		server, err := o.behind(ctx, i, t.failed)
		if err != nil {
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
		t.failed504(ctx, w, "The sound could not be read here.", err)
		return
	}
	if len(pcm) < perSec/10 {
		refuse(w, http.StatusBadRequest, "The file has no sound that this model can read.")
		return
	}
	if len(pcm) > int(t.longest.Seconds()*perSec) {
		// iogridd knows this refusal by its first words (daemon/crates/workload-ai/src/front.rs).
		refuse(w, http.StatusBadRequest, fmt.Sprintf("A sound may be %g minutes long. Please send it in parts.", t.longest.Minutes()))
		return
	}
	a, err := t.hear(ctx, server, q, pcm)
	if errors.Is(err, errLanguage) {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			t.failed504(ctx, w, "The sound could not be written down.", err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

// failed504 is failed, and a call that had no more time is told so: it was slow here, and nothing broke.
func (t *transcriber) failed504(ctx context.Context, w http.ResponseWriter, what string, err error) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		log.Printf("a sound was not written down within %s", t.timeout)
		refuse(w, http.StatusGatewayTimeout, "It took too long.")
		return
	}
	failed(w, what, err)
}

// readForm takes the four fields that a customer may set, each within its limits. Every other one is left out,
// and hear writes the form for whisper-server anew: with some of its fields it writes past the end of its
// memory, and one of its addresses opens any file.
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
			if q.language = string(value); !aLanguage.MatchString(q.language) {
				return nil, errors.New("language must be two small letters, like en.") //nolint:staticcheck // it is for people
			}
		case "prompt":
			if q.prompt = string(value); len(value) > maxPrompt || !utf8.Valid(value) {
				return nil, errors.New("prompt may be 8 KiB of text.") //nolint:staticcheck // it is for people
			}
		case "temperature":
			n, err := strconv.ParseFloat(string(value), 32)
			if err != nil || !(n >= 0 && n <= 1) {
				return nil, errors.New("temperature must be 0 to 1.") //nolint:staticcheck // it is for people
			}
			// As we have read it: whisper fails at a number like 1e-40.
			q.temperature = strconv.FormatFloat(n, 'f', 2, 64)
		}
	}
}

// plain makes 16 kHz out of any sound. No error and no sound: the file is none. ffmpeg gets it through a pipe, and
// may open nothing else: a sound is never in a file, and a file that names others gets none of them.
func (t *transcriber) plain(ctx context.Context, sound []byte) ([]byte, error) {
	cmd := command(ctx, t.ffmpeg, "-nostdin", "-v", "quiet", "-protocol_whitelist", "pipe", "-format_whitelist", formats,
		"-i", "pipe:0", "-map", "0:a:0", "-t", strconv.Itoa(int(t.longest.Seconds())+1), "-ac", "1", "-ar", "16000", "-f", "s16le", "-protocol_whitelist", "pipe", "pipe:1")
	cmd.Stdin = inOrder(sound)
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

// hear asks for each piece, one after another. Only a model that does not take any sound as one gets it in pieces.
func (t *transcriber) hear(ctx context.Context, server *http.Client, q *asked, pcm []byte) (*answer, error) {
	if t.piece == 0 {
		return t.ask(ctx, server, q, pcm)
	}
	all, done := &answer{Task: "transcribe", Duration: float64(len(pcm)) / perSec, Words: []word{}, Segments: []segment{}}, 0
	for _, piece := range pieces(pcm, int(t.piece.Seconds())*perSec) {
		if !nobody(piece) {
			a, err := t.ask(ctx, server, q, piece)
			if err != nil {
				return nil, err
			}
			all.add(a, float64(done)/perSec)
		}
		done += len(piece)
	}
	return all, nil
}

// ask asks whisper-server.
func (t *transcriber) ask(ctx context.Context, server *http.Client, q *asked, pcm []byte) (*answer, error) {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://engine/inference", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := server.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnprocessableEntity {
		return nil, errLanguage
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the model answers %d", resp.StatusCode)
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
