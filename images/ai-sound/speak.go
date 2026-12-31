package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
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
	"unicode/utf8"
)

// talker speaks one text at a time. It is the only thing that differs from one engine to the next.
type talker interface {
	// say gives the plain sound of a text to hear, in pieces, as soon as each is made: one channel, 16 bits,
	// and so many samples in a second. speed is how fast the listener hears it, 1 is as it was spoken.
	say(ctx context.Context, voice, text string, speed float64, hear func(rate int, sound []byte) error) error
}

// speaker has -at-once talkers for each voice. A server has all voices at once; a Piper has one.
type speaker struct {
	options
	free   map[string]chan talker
	failed chan error
}

func startSpeak(ctx context.Context, o options) (engine, error) {
	if len(o.voices) == 0 {
		return nil, errors.New("no -voice is named")
	}
	for name := range o.louder {
		if _, ok := o.voices[name]; !ok {
			return nil, fmt.Errorf("-louder names %s, and there is no such -voice", name)
		}
	}
	s := &speaker{options: o, free: map[string]chan talker{}, failed: make(chan error, o.atOnce*len(o.voices))}
	var all chan talker
	if o.voiceAs != "" {
		all = make(chan talker, o.atOnce)
		for i := range o.atOnce {
			server, err := o.behind(ctx, i, s.failed)
			if err != nil {
				return nil, err
			}
			all <- &spoken{o, server, map[string]float64{}}
		}
	}
	for name, file := range o.voices {
		if s.free[name] = all; all == nil {
			s.free[name] = make(chan talker, o.atOnce)
			for range o.atOnce {
				p, err := s.startPiper(ctx, file)
				if err != nil {
					return nil, err
				}
				s.free[name] <- p
			}
		}
		// The first sentence loads what has to be loaded, and shows that the voice speaks, and how fast.
		for range o.atOnce {
			t, sound := <-s.free[name], 0
			if err := t.say(ctx, name, firstSentence, 1, func(_ int, piece []byte) error { sound += len(piece); return nil }); err != nil || sound == 0 {
				return nil, fmt.Errorf("the voice %s does not speak: %w", name, err)
			}
			s.free[name] <- t
		}
	}
	return s, nil
}

func (s *speaker) Failed() <-chan error { return s.failed }

// spoken is a server that has OpenAI's call for speech and gives the sound while it makes it: audio.cpp.
type spoken struct {
	options
	server *http.Client
	pace   map[string]float64 // the seconds that each voice needs for a letter
}

// once has a text said by the engine. That it ends well says only that the voice came to an end, not that the text did.
func (s *spoken) once(ctx context.Context, voice, text string, hear func([]byte) error) error {
	// Of a customer there is only the text in it. The server has more fields, and some of them name files.
	body, _ := json.Marshal(map[string]any{
		"model": "voice", "input": text, "response_format": "pcm", "stream_format": "sse",
		"options": map[string]string{s.voiceAs: s.voices[voice]},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://engine/v1/audio/speech", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.server.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the engine answers %d", resp.StatusCode)
	}
	heard := 0
	events := bufio.NewReader(resp.Body)
	for {
		line, err := events.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("the sound broke off: %w", err)
		}
		line, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		var event struct {
			Type  string `json:"type"`
			Audio string `json:"audio"`
		}
		if err := json.Unmarshal(line, &event); err != nil {
			return errors.New("the engine says something that nobody knows")
		}
		switch event.Type {
		case "speech.audio.delta":
			piece, err := base64.StdEncoding.DecodeString(event.Audio)
			if err != nil {
				return errors.New("a piece of the sound is broken")
			}
			if err := hear(piece); err != nil {
				return err
			}
			heard += len(piece)
		case "speech.audio.done":
			if heard < 2 {
				return errors.New("the engine made no sound")
			}
			return nil
		default:
			// Its own words are not repeated: there may be some of the customer in them.
			return errors.New("the engine could not finish")
		}
	}
}

// tail is what follows the last sample of a voice. ZONOS3 sometimes stops in the middle of a wave, right after the
// last word: that is heard as a click, and as somebody who was cut off. Nothing of the voice is changed. The wave
// goes to zero in five milliseconds, and then it is quiet for a quarter of a second, as after every sentence.
func tail(rate, last int) []byte {
	down := rate / 200
	sound := make([]byte, 2*(down+rate/4))
	for i := range down {
		binary.LittleEndian.PutUint16(sound[2*i:], uint16(int16(last*(down-1-i)/down)))
	}
	return sound
}

// piper is one that runs. It reads a line of JSON for each sentence, writes the sound into the file that the
// line names, and prints the name of the file when it is done.
type piper struct {
	in   io.Writer
	out  *bufio.Reader
	file string
}

func (s *speaker) startPiper(ctx context.Context, voice string) (*piper, error) {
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

// say speaks sentence by sentence: Piper gives a sound only when it is whole.
func (p *piper) say(ctx context.Context, _, text string, _ float64, hear func(int, []byte) error) error {
	for _, one := range sentences(text) {
		sound, rate, err := p.sentence(one)
		if err := errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		if err := hear(rate, sound); err != nil {
			return err
		}
	}
	return nil
}

func (p *piper) sentence(sentence string) (sound []byte, rate int, err error) {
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
	if len(wav) <= 44 || string(wav[:4]) != "RIFF" || string(wav[36:40]) != "data" {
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
	// Letters without a meaning, which fonts use for pictures. ZONOS3 uses two of them for itself.
	q.Input = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Co, r) {
			return ' '
		}
		return r
	}, q.Input)
	free, codec := s.free[q.Voice], codecs[q.Format]
	if len(sentences(q.Input)) == 0 || free == nil || codec == nil || !(q.Speed >= 0.25 && q.Speed <= 4) {
		refuse(w, http.StatusBadRequest, "input is empty, or voice, response_format or speed is not known here.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	var t talker
	select {
	case t = <-free:
		defer func() { free <- t }()
	case <-ctx.Done():
		return
	}
	out := &flushed{ResponseWriter: w}
	var in io.WriteCloser
	var short *shorter
	var loud *louder
	end := func() error { return nil }
	err := t.say(ctx, q.Voice, q.Input, q.Speed, func(rate int, sound []byte) (err error) {
		if in == nil {
			args := append([]string{"-v", "quiet", "-probesize", "32", "-analyzeduration", "0", "-f", "s16le", "-ar", strconv.Itoa(rate), "-ac", "1", "-i", "pipe:0", "-af", tempo(q.Speed)}, codec...)
			cmd := command(ctx, s.ffmpeg, append(args, "-flush_packets", "1", "pipe:1")...)
			if in, err = cmd.StdinPipe(); err != nil {
				return err
			}
			cmd.Stdout = out
			if err = cmd.Start(); err != nil {
				return err
			}
			end = cmd.Wait
			short, loud = newShorter(rate), newLouder(rate, s.louder[q.Voice])
		}
		_, err = in.Write(loud.hear(short.hear(sound)))
		return err
	})
	if in != nil {
		if err == nil {
			_, err = in.Write(append(loud.hear(short.rest()), loud.rest()...))
		}
		_ = in.Close()
	}
	if err := errors.Join(err, end(), ctx.Err()); err != nil {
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

// tempo changes the speed and not the height of the voice. One filter of ffmpeg goes from 0.5 on. At the usual speed
// there is none: it would hold back the first sound, and lose the last samples.
func tempo(speed float64) string {
	if speed == 1 {
		return "anull"
	}
	if speed < 0.5 {
		return fmt.Sprintf("atempo=0.5,atempo=%g", speed/0.5)
	}
	return fmt.Sprintf("atempo=%g", speed)
}

const firstSentence = "This is the first sentence, and it shows how long this voice needs for what it has to say."

// noEnd are words before a point that does not end the sentence. Where one is missing, the voice takes a breath there.
var noEnd = map[string]bool{"Mr": true, "Mrs": true, "Ms": true, "Dr": true, "Prof": true, "St": true, "No": true, "Nr": true, "Fig": true, "vs": true}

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
		if r == '\n' || strings.ContainsRune("。！？", r) || strings.ContainsRune(".!?", r) && last && one.Len() > 20 && (r != '.' || !goesOn(one.String(), runes[i+1:])) {
			end()
		}
	}
	end()
	return all
}

// goesOn says whether a sentence goes on after its last point: after "e.g." or "Dr.", or when a small letter follows.
func goesOn(said string, rest []rune) bool {
	word := strings.TrimSuffix(said[strings.LastIndexFunc(said, unicode.IsSpace)+1:], ".")
	word = word[strings.LastIndex(word, ".")+1:]
	next := strings.TrimSpace(string(rest[:min(len(rest), 9)]))
	first, _ := utf8.DecodeRuneInString(next)
	return next != "" && (unicode.IsLower(first) || noEnd[word] || utf8.RuneCountInString(word) == 1 && unicode.IsLetter([]rune(word)[0]))
}
