package ai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/iogrid/iogrid/coordinator/shared/direct"
)

func isLate(err error) bool { return errors.Is(err, context.DeadlineExceeded) }

// recording is a body of POST /v1/ai/audio/transcriptions. With a prompt and response_format=verbose_json it
// is the one call that a voice interview needs for the last pass over an answer: the words with their times.
type recording struct {
	model, language, prompt, format, temperature string
	words, segments                              bool
	sound                                        []byte
}

// maxPrompt is more than any model takes of the words before.
const maxPrompt = 8 << 10

func readRecording(r *http.Request) (*recording, *failure) {
	form, err := r.MultipartReader()
	if err != nil {
		return nil, bad("The body must be multipart/form-data with a file.")
	}
	q := &recording{format: "json"}
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, unread(err)
		}
		if part.FormName() == "file" {
			if q.sound, err = io.ReadAll(io.LimitReader(part, maxSound+1)); err != nil {
				return nil, unread(err)
			}
			if len(q.sound) > maxSound {
				return nil, &failure{status: http.StatusRequestEntityTooLarge, code: "too_large", message: "A sound may have 25 MB."}
			}
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(part, maxPrompt+1))
		if err != nil {
			return nil, unread(err)
		}
		if no := q.set(part.FormName(), string(raw)); no != nil {
			return nil, no
		}
	}
	// Up to its end, or the connection keeps the limit for a body that is still on its way.
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return nil, unread(err)
	}
	switch {
	case len(q.sound) == 0:
		return nil, bad("file is missing, or empty.")
	case (q.words || q.segments) && q.format != "verbose_json":
		return nil, bad("timestamp_granularities needs response_format=verbose_json.")
	}
	q.segments = q.segments || !q.words
	return q, nil
}

func (q *recording) set(name, value string) *failure {
	if len(value) > maxPrompt || !utf8.ValidString(value) {
		return bad(fmt.Sprintf("%.40q is too long, or no text.", name))
	}
	switch name {
	case "model":
		q.model = value
	case "language":
		if len(value) < 2 || len(value) > 3 || strings.Trim(value, "abcdefghijklmnopqrstuvwxyz") != "" {
			return bad("language must be two small letters, like en.")
		}
		q.language = value
	case "prompt":
		q.prompt = value
	case "response_format":
		if !slices.Contains([]string{"json", "text", "verbose_json"}, value) {
			return bad("response_format must be json, text or verbose_json.")
		}
		q.format = value
	case "temperature":
		if t, err := strconv.ParseFloat(value, 64); err != nil || !(t >= 0 && t <= 1) {
			return bad("temperature must be 0 to 1.")
		}
		q.temperature = value
	case "timestamp_granularities[]", "timestamp_granularities":
		q.words, q.segments = q.words || value == "word", q.segments || value == "segment"
		if value != "word" && value != "segment" {
			return bad("timestamp_granularities must be word or segment.")
		}
	case "stream":
		if value != "false" {
			return bad("A transcript comes in one piece: leave stream out.")
		}
	default:
		return bad(fmt.Sprintf("%.40q is not a field that ioGrid takes.", name))
	}
	return nil
}

// longest is how long the sound can be at most: for a plain WAV what it says, for the others what its size
// allows at 6 kbit/s, the least that speech is packed into.
func (q *recording) longest() time.Duration {
	return lasts(len(q.sound), max(750, q.rate()))
}

func lasts(size, rate int) time.Duration {
	return time.Duration(size) * time.Second / time.Duration(rate)
}

// rate is how many bytes a second of a plain WAV has. 0: it is another file.
func (q *recording) rate() int {
	b := q.sound
	if len(b) <= 44 || string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || binary.LittleEndian.Uint16(b[20:]) != 1 {
		return 0
	}
	channels, samples, bits := binary.LittleEndian.Uint16(b[22:]), binary.LittleEndian.Uint32(b[24:]), binary.LittleEndian.Uint16(b[34:])
	if channels > 8 || samples > 192_000 || bits > 32 {
		return 0
	}
	return int(channels) * int(samples) * int(bits) / 8
}

// plain is how long the sound of a plain WAV is, by its length alone. 0: nobody knows before the file is read.
func (q *recording) plain() time.Duration {
	rate := q.rate()
	if rate == 0 {
		return 0
	}
	// Pieces with a name and a length each. The sound is one of them, and pictures and names may be others.
	for b := q.sound[12:]; len(b) >= 8; {
		size := int(binary.LittleEndian.Uint32(b[4:]))
		if string(b[:4]) == "data" {
			return lasts(min(size, len(b)-8), rate)
		}
		if size += size % 2; size > len(b)-8 {
			break
		}
		b = b[8+size:]
	}
	return 0
}

// forModel is the form that the model gets. The name that the file has at the customer stays with us.
func (q *recording) forModel(m Model) (body []byte, contentType string) {
	b := bytes.NewBuffer(make([]byte, 0, len(q.sound)+maxPrompt+1024))
	form := multipart.NewWriter(b)
	for _, f := range [][2]string{{"model", m.Name}, {"language", q.language}, {"prompt", q.prompt}, {"temperature", q.temperature},
		{"response_format", "verbose_json"}, {"timestamp_granularities[]", "word"}, {"timestamp_granularities[]", "segment"}} {
		if f[1] != "" {
			_ = form.WriteField(f[0], f[1]) // a buffer takes everything
		}
	}
	part, _ := form.CreateFormFile("file", "sound")
	_, _ = part.Write(q.sound)
	_ = form.Close()
	return b.Bytes(), form.FormDataContentType()
}

// transcript is the answer of the model, and with verbose_json that of the customer.
type transcript struct {
	Task     string            `json:"task"`
	Language string            `json:"language"`
	Duration float64           `json:"duration"`
	Text     string            `json:"text"`
	Words    []json.RawMessage `json:"words,omitempty"`
	Segments []json.RawMessage `json:"segments,omitempty"`
	Usage    heard             `json:"usage"`
}

type heard struct {
	Type    string `json:"type"`
	Seconds int    `json:"seconds"`
}

func (d *Door) transcribe(w http.ResponseWriter, r *http.Request) {
	who, no := d.caller(r)
	if no != nil {
		d.refuse(w, r, Transcript, no)
		return
	}
	// The sound is here twice: as it came, and in the form for the model.
	defer d.keep(r, who, 2)()
	q, no := readRecording(r)
	if no != nil {
		d.refuse(w, r, Transcript, no)
		return
	}
	m, no := d.model(q.model, Transcript)
	if no != nil {
		no.write(w)
		return
	}
	body, contentType := q.forModel(m)
	a, no := d.ask(r.Context(), call{
		who: who, model: m, units: direct.TranscriptUnits(q.longest()),
		path: "/v1/audio/transcriptions", contentType: contentType, body: body, within: 2 * time.Minute, atLeast: q.plain(),
	})
	if no != nil {
		no.write(w)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(a.Body, maxQuestion+1))
	var t transcript
	if err != nil || len(raw) > maxQuestion || json.Unmarshal(raw, &t) != nil || !(t.Duration > 0 && t.Duration < 1e6) {
		how, no := itBroke, broken
		if isLate(err) {
			how, no = tooLate, late
		}
		a.end(how, 0)
		no.write(w)
		return
	}
	out := pieces(w)
	howLong(out.Header(), a.Header)
	q.write(out, t)
	a.end(answered, direct.TranscriptUnits(time.Duration(t.Duration*float64(time.Second))))
}

func (q *recording) write(w writer, t transcript) {
	contentType, body := "application/json", []byte(nil)
	t.Usage = heard{"duration", int(t.Duration + 0.999)}
	switch q.format {
	case "text":
		contentType, body = "text/plain; charset=utf-8", []byte(t.Text+"\n")
	case "json":
		body, _ = json.Marshal(struct {
			Text  string `json:"text"`
			Usage heard  `json:"usage"`
		}{t.Text, t.Usage})
	default:
		if !q.words {
			t.Words = nil
		}
		if !q.segments {
			t.Segments = nil
		}
		body, _ = json.Marshal(t)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// maxSpoken is the longest text of one call, as at OpenAI.
const maxSpoken = 4096

var soundTypes = map[string]string{"mp3": "audio/mpeg", "wav": "audio/wav", "opus": "audio/ogg"}

// speak is POST /v1/ai/audio/speech: a text in, its sound out, as it is made.
func (d *Door) speak(w http.ResponseWriter, r *http.Request) {
	who, no := d.caller(r)
	if no != nil {
		d.refuse(w, r, Speech, no)
		return
	}
	defer d.keep(r, who, 1)()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		d.refuse(w, r, Speech, unread(err))
		return
	}
	var q struct {
		Model  string  `json:"model"`
		Input  string  `json:"input"`
		Voice  string  `json:"voice"`
		Format string  `json:"response_format"`
		Speed  float64 `json:"speed"`
	}
	q.Format, q.Speed = "mp3", 1
	strict := json.NewDecoder(bytes.NewReader(body))
	strict.DisallowUnknownFields()
	if strict.Decode(&q) != nil {
		bad("The body must be a JSON object with model, input, voice, response_format and speed, and nothing else.").write(w)
		return
	}
	m, no := d.model(q.Model, Speech)
	if no != nil {
		no.write(w)
		return
	}
	characters := utf8.RuneCountInString(q.Input)
	switch {
	case strings.TrimSpace(q.Input) == "" || characters > maxSpoken:
		no = bad("input must have 1 to 4096 characters.")
	case !slices.Contains(m.Voices, q.Voice):
		no = bad("voice must be one of these: " + strings.Join(m.Voices, ", ") + ".")
	case soundTypes[q.Format] == "":
		no = bad("response_format must be mp3, wav or opus.")
	case !(q.Speed >= 0.25 && q.Speed <= 4):
		no = bad("speed must be 0.25 to 4.")
	}
	if no != nil {
		no.write(w)
		return
	}
	units := direct.SpeechUnits(characters)
	forModel, _ := json.Marshal(q)
	a, no := d.ask(r.Context(), call{
		who: who, model: m, units: units, path: "/v1/audio/speech", contentType: "application/json", body: forModel, within: 2 * time.Minute,
	})
	if no != nil {
		no.write(w)
		return
	}
	// The first piece decides between an error and a sound. After it, a sound can only break off.
	piece := make([]byte, 32<<10)
	n, err := io.ReadAtLeast(a.Body, piece, 1)
	if n == 0 {
		how, no := itBroke, broken
		if isLate(err) {
			how, no = tooLate, late
		}
		a.end(how, 0)
		no.write(w)
		return
	}
	a.begun()
	how, out := answered, pieces(w)
	out.Header().Set("Content-Type", soundTypes[q.Format])
	howLong(out.Header(), a.Header)
	for {
		if _, gone := out.Write(piece[:n]); gone != nil {
			how = hungUp
			break
		}
		if err == nil {
			n, err = a.Body.Read(piece)
		}
		if err != nil && n == 0 {
			break
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		if r.Context().Err() == nil {
			how = itBroke
			if isLate(err) {
				how = tooLate
			}
			a.end(how, 0)
			panic(http.ErrAbortHandler) // so that he does not take half a sound for a whole one
		}
		how = hungUp
	}
	a.end(how, units)
}
