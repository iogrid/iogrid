// transcribe-server keeps one model of transcribe.cpp in memory and writes down what is said. It takes the call
// that ai-sound makes to whisper-server and gives the same answer, so ai-sound stands in front of both.
//
//	transcribe-server --model FILE --host SOCKET [--threads 4] [--processor]
//
// It answers POST /inference and GET /health, one call at a time. The library behind it reads one file, the
// model, which iogridd has checked. Of a customer it gets nothing but samples: ffmpeg has read his file before.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const (
	rate = 16000
	// maxBody is an hour of sound and the form around it. ai-sound has cut it before.
	maxBody = 3600*rate*2 + 1<<20
)

// ear is a model that is loaded.
type ear interface {
	// hear writes down samples from -1 to 1. An empty language: the model finds it out.
	hear(ctx context.Context, samples []float32, language string) (*heard, error)
}

// errLanguage: this model does not know the language.
var errLanguage = errors.New("the model does not know this language")

// heard is the part of whisper-server's answer that ai-sound reads.
type heard struct {
	Language string    `json:"language"`
	Segments []segment `json:"segments"`
}

type segment struct {
	ID    int     `json:"id"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
	Words []word  `json:"words"`
}

// word has a space before it, as whisper's have: ai-sound sees by it where a word begins.
type word struct {
	Word  string  `json:"word"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("transcribe-server", flag.ContinueOnError)
	model := flags.String("model", "", "the file of the model")
	host := flags.String("host", "", "the file on which it listens")
	threads := flags.Int("threads", 0, "threads for what the processor does; 0: the library decides")
	processor := flags.Bool("processor", false, "without the graphics chip, for a trial")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *model == "" || *host == "" || flags.NArg() > 0 {
		return errors.New("usage: transcribe-server --model FILE --host SOCKET")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	e, err := load(*model, *threads, *processor)
	if err != nil {
		return err
	}
	socket, err := net.Listen("unix", *host)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler(e), ReadHeaderTimeout: 10 * time.Second}
	ended := make(chan error, 1)
	go func() { ended <- server.Serve(socket) }()
	log.Print("ready")
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	last, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return server.Shutdown(last)
}

// handler gives the model one call at a time; the next one waits.
func handler(e ear) http.Handler {
	turn := make(chan struct{}, 1)
	m := http.NewServeMux()
	m.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	m.HandleFunc("POST /inference", func(w http.ResponseWriter, r *http.Request) {
		language, samples, err := readForm(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case turn <- struct{}{}:
			defer func() { <-turn }()
		case <-r.Context().Done():
			return
		}
		h, err := e.hear(r.Context(), samples, language)
		switch {
		case r.Context().Err() != nil:
		case errors.Is(err, errLanguage):
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		case err != nil:
			log.Print(err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(h)
		}
	})
	return m
}

// readForm takes the sound and its language. The other fields are for whisper, the words before among them: a
// model that takes no hint must not get one as if it did.
func readForm(w http.ResponseWriter, r *http.Request) (language string, samples []float32, err error) {
	form, err := (&http.Request{Header: r.Header, Body: http.MaxBytesReader(w, r.Body, maxBody)}).MultipartReader()
	if err != nil {
		return "", nil, errors.New("the body is no form")
	}
	var sound []byte
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, errors.New("the body broke off")
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return "", nil, errors.New("the body broke off, or is too large")
		}
		switch part.FormName() {
		case "file":
			sound = value
		case "language":
			language = string(value)
		}
	}
	if language == "auto" {
		language = ""
	}
	if strings.Trim(language, "abcdefghijklmnopqrstuvwxyz") != "" || len(language) > 3 {
		return "", nil, errors.New("the language is no code")
	}
	samples, err = plain(sound)
	return language, samples, err
}

// wavHead is that of one channel with 16 kHz and 16 bits, without its two sizes: the only one that ai-sound writes.
const wavHead = "RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data"

func plain(wav []byte) ([]float32, error) {
	if len(wav) < len(wavHead)+4+2 || string(wav[:4]) != wavHead[:4] || string(wav[8:len(wavHead)]) != wavHead[8:] {
		return nil, fmt.Errorf("the sound is not one of ai-sound, with %d Hz", rate)
	}
	sound := wav[len(wavHead)+4:]
	samples := make([]float32, len(sound)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(sound[2*i:]))) / 32768
	}
	return samples, nil
}
