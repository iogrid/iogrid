package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// speaker has -at-once Pipers for each voice, each with its voice loaded.
type speaker struct {
	options
	free   map[string]chan *piper
	failed chan error
}

func startSpeak(ctx context.Context, o options) (engine, error) {
	if len(o.voices) == 0 {
		return nil, errors.New("no -voice is named")
	}
	s := &speaker{options: o, free: map[string]chan *piper{}, failed: make(chan error, o.atOnce*len(o.voices))}
	for name, file := range o.voices {
		s.free[name] = make(chan *piper, o.atOnce)
		for range o.atOnce {
			p, err := s.start(ctx, file)
			if err != nil {
				return nil, err
			}
			// The first sentence loads what has to be loaded, and shows that the voice speaks.
			if sound, rate, err := p.say("One."); err != nil || len(sound) == 0 || rate == 0 {
				return nil, fmt.Errorf("the voice %s does not speak: %w", name, err)
			}
			s.free[name] <- p
		}
	}
	return s, nil
}

func (s *speaker) Failed() <-chan error { return s.failed }

// piper is one that runs. It reads a line of JSON for each sentence, writes the sound into the file that the
// line names, and prints the name of the file when it is done.
type piper struct {
	in   io.Writer
	out  *bufio.Reader
	file string
}

func (s *speaker) start(ctx context.Context, voice string) (*piper, error) {
	dir, err := os.MkdirTemp(s.scratch, "voice-")
	if err != nil {
		return nil, err
	}
	args := append(append([]string{}, s.engine[1:]...), "--model", voice, "--json-input", "--quiet")
	cmd := command(ctx, s.engine[0], args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	r, w := io.Pipe()
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		err := fmt.Errorf("piper has ended: %w", errors.Join(cmd.Wait(), ctx.Err()))
		_ = w.CloseWithError(err)
		_ = os.RemoveAll(dir)
		s.failed <- err
	}()
	return &piper{in, bufio.NewReader(r), filepath.Join(dir, "said.wav")}, nil
}

// say returns the plain sound of one sentence, and its samples in a second.
func (p *piper) say(sentence string) (sound []byte, rate int, err error) {
	line, _ := json.Marshal(map[string]string{"text": sentence, "output_file": p.file})
	if _, err := p.in.Write(append(line, '\n')); err != nil {
		return nil, 0, err
	}
	if _, err := p.out.ReadString('\n'); err != nil {
		return nil, 0, err
	}
	wav, err := os.ReadFile(p.file)
	if err != nil {
		return nil, 0, err
	}
	if len(wav) < 44 || string(wav[:4]) != "RIFF" || string(wav[36:40]) != "data" {
		return nil, 0, errors.New("piper wrote no sound")
	}
	return wav[44:], int(binary.LittleEndian.Uint32(wav[24:])), nil
}

// codecs are the arguments of ffmpeg for each form.
var codecs = map[string][]string{
	"mp3":  {"-c:a", "libmp3lame", "-b:a", "96k", "-f", "mp3"},
	"opus": {"-c:a", "libopus", "-b:a", "48k", "-f", "ogg"},
	"wav":  {"-c:a", "pcm_s16le", "-f", "wav"},
}

func (s *speaker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/speech" {
		refuse(w, http.StatusNotFound, "There is nothing here.")
		return
	}
	q := struct {
		Input  string  `json:"input"`
		Voice  string  `json:"voice"`
		Format string  `json:"response_format"`
		Speed  float64 `json:"speed"`
	}{Format: "mp3", Speed: 1}
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q) != nil {
		refuse(w, http.StatusBadRequest, "The body must be a JSON object.")
		return
	}
	said, free, codec := sentences(q.Input), s.free[q.Voice], codecs[q.Format]
	if len(said) == 0 || free == nil || codec == nil || !(q.Speed >= 0.25 && q.Speed <= 4) {
		refuse(w, http.StatusBadRequest, "input is empty, or voice, response_format or speed is not known here.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	var p *piper
	select {
	case p = <-free:
		defer func() { free <- p }()
	case <-ctx.Done():
		return
	}
	first, rate, err := p.say(said[0])
	if err != nil {
		failed(w, "The text could not be spoken.", err)
		return
	}
	args := append([]string{"-v", "quiet", "-f", "s16le", "-ar", strconv.Itoa(rate), "-ac", "1", "-i", "pipe:0", "-af", tempo(q.Speed)}, codec...)
	cmd := command(ctx, s.ffmpeg, append(args, "-flush_packets", "1", "pipe:1")...)
	in, err := cmd.StdinPipe()
	if err != nil {
		failed(w, "The text could not be spoken.", err)
		return
	}
	out := &flushed{ResponseWriter: w}
	cmd.Stdout = out
	if err := cmd.Start(); err != nil {
		failed(w, "The text could not be spoken.", err)
		return
	}
	for i, sound := 0, first; err == nil; {
		if _, err = in.Write(sound); err != nil || ctx.Err() != nil {
			break
		}
		if i++; i == len(said) {
			break
		}
		sound, _, err = p.say(said[i])
	}
	_ = in.Close()
	if err := errors.Join(err, cmd.Wait(), ctx.Err()); err != nil {
		if !out.began && r.Context().Err() == nil {
			failed(w, "The text could not be spoken.", err)
			return
		}
		panic(http.ErrAbortHandler) // so that nobody takes half a sound for a whole one
	}
}

// flushed sends every piece at once.
type flushed struct {
	http.ResponseWriter
	began bool
}

func (f *flushed) Write(p []byte) (int, error) {
	f.began = true
	n, err := f.ResponseWriter.Write(p)
	if err == nil {
		err = http.NewResponseController(f.ResponseWriter).Flush()
	}
	return n, err
}

// tempo changes the speed and not the height of the voice. One filter of ffmpeg goes from 0.5 on.
func tempo(speed float64) string {
	if speed < 0.5 {
		return fmt.Sprintf("atempo=0.5,atempo=%g", speed/0.5)
	}
	return fmt.Sprintf("atempo=%g", speed)
}

// sentences cuts a text where a voice takes a breath, so that the first sound comes before the last one is
// made. A sentence is one line.
func sentences(text string) []string {
	var all []string
	var one strings.Builder
	end := func() {
		if s := strings.Join(strings.Fields(one.String()), " "); strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
			all = append(all, s)
		}
		one.Reset()
	}
	runes := []rune(text)
	for i, r := range runes {
		one.WriteRune(r)
		last := i == len(runes)-1 || unicode.IsSpace(runes[i+1])
		if r == '\n' || strings.ContainsRune("。！？", r) || strings.ContainsRune(".!?", r) && last && one.Len() > 20 {
			end()
		}
	}
	end()
	return all
}
