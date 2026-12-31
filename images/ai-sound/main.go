// ai-sound stands in the images for sound, and natively on a Mac, in front of a program that knows nothing of
// OpenAI's API: whisper.cpp or transcribe.cpp, which write down what is said, and Piper or audio.cpp, which speak.
//
//	ai-sound transcribe [-at-once 2] -- whisper-server --model FILE --host 127.0.0.1 --port {port}
//	ai-sound speak [-at-once 2] -voice ljspeech=FILE -voice norman=FILE -- piper
//	ai-sound speak -voice-as OPTION -rate 44100 -voice savannah=FILE -louder savannah=13 -- audiocpp_server --host unix:{socket} ...
//
// On a Mac all of it listens on a file, and no port is open: -listen unix:FILE, and --host {socket}.
//
// It answers POST /v1/audio/transcriptions or POST /v1/audio/speech, and GET /health as soon as it can take a
// call. Whoever asks has been checked by the door of ioGrid already: there is no key here.
//
// A sound or a text is never in a file, with one exception: Piper writes what it speaks into the folder -scratch, so
// that has to be memory and no disk. On a Mac there is no Piper, and iogridd lets nothing here write into a file
// (daemon/crates/workload-ai/src/keeper.rs). Nothing of a call is ever printed, and what the programs behind print
// is thrown away.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type options struct {
	atOnce  int
	scratch string // a folder in memory, for sockets and for Piper
	ffmpeg  string
	voices  map[string]string  // the file of each voice
	louder  map[string]float64 // by how many decibels a voice is made louder; the others stay as they are
	voiceAs string             // the option of a server that gets this file; none: the program behind is Piper
	rate    int                // samples in a second of what that server speaks
	engine  []string           // the program behind, and its arguments
	fit     bool               // listen only as long as the sound is
	longest time.Duration      // of one sound
	piece   time.Duration      // what the program behind takes as one; 0: any sound
	warm    string             // a sound of ours, written down once before the first call
	timeout time.Duration
}

// engine is one of the two kinds. It is ready when the function that started it has returned.
type engine interface {
	http.Handler
	// Failed says that a program behind has ended by itself. The container ends then, and gets started again.
	Failed() <-chan error
}

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: ai-sound transcribe|speak [flags] -- program [arguments]")
	}
	o := options{voices: map[string]string{}, louder: map[string]float64{}, timeout: 5 * time.Minute}
	flags := flag.NewFlagSet("ai-sound "+args[0], flag.ContinueOnError)
	listen := flags.String("listen", ":8080", "address, or unix:FILE")
	flags.IntVar(&o.atOnce, "at-once", 2, "calls that are answered at a time")
	flags.StringVar(&o.scratch, "scratch", "/dev/shm", "folder for the sockets, and for what Piper speaks: memory, and no disk")
	flags.StringVar(&o.ffmpeg, "ffmpeg", "ffmpeg", "the program that reads and writes the forms of sound")
	flags.BoolVar(&o.fit, "fit", false, "a short sound is heard as a short one, and not as 30 seconds: faster, and not for a model with a half for the Neural Engine")
	flags.DurationVar(&o.longest, "longest", time.Hour, "of one sound: the program behind keeps all of it in memory")
	flags.StringVar(&o.warm, "warm", "", "a sound that is written down once before the first call")
	flags.StringVar(&o.voiceAs, "voice-as", "", "the program behind is a server with OpenAI's call for speech, and gets the file of a voice as this option")
	flags.IntVar(&o.rate, "rate", 24000, "samples in a second of what that server speaks")
	flags.Func("voice", "name=file of a voice, more than once", func(s string) error {
		name, file, ok := strings.Cut(s, "=")
		if !ok {
			return errors.New("it must be name=file")
		}
		o.voices[name] = file
		return nil
	})
	flags.Func("louder", "name=decibels by which a voice is made louder, up to 20, more than once", o.raise)
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if o.engine = flags.Args(); len(o.engine) == 0 || o.atOnce < 1 {
		return errors.New("the program behind is missing, or -at-once is not 1 or more")
	}
	o.piece = hearsAtOnce(o.engine)
	start := map[string]func(context.Context, options) (engine, error){"transcribe": startTranscribe, "speak": startSpeak}[args[0]]
	if start == nil {
		return fmt.Errorf("%q is neither transcribe nor speak", args[0])
	}

	// Where nothing may write into a file, a program that tries hears no, and goes on. This word of the system would end it.
	// Those that are started here take it over.
	signal.Ignore(syscall.SIGXFSZ)
	// The first of its process group, as on a Mac: then all of the group is ours.
	if syscall.Getpgrp() == os.Getpid() {
		// The keeper says who it is: it may be gone before this line.
		parent, err := strconv.Atoi(os.Getenv("IOGRID_KEEPER"))
		if err != nil {
			parent = os.Getppid()
		}
		go withParent(parent, func() { _ = syscall.Kill(0, syscall.SIGKILL) })
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	network, address := "tcp", *listen
	if file, ok := strings.CutPrefix(address, "unix:"); ok {
		network, address = "unix", file
	}
	socket, err := net.Listen(network, address)
	if err != nil {
		return err
	}
	e, err := start(ctx, o)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: withHealth(e), ReadHeaderTimeout: 10 * time.Second}
	ended := make(chan error, 1)
	go func() { ended <- server.Serve(socket) }()
	log.Print("ready")
	select {
	case err := <-ended:
		return err
	case err := <-e.Failed():
		return err
	case <-ctx.Done():
	}
	last, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return server.Shutdown(last)
}

// raise reads one -louder.
func (o options) raise(s string) error {
	name, by, _ := strings.Cut(s, "=")
	decibels, err := strconv.ParseFloat(by, 64)
	if err != nil || !(decibels > 0 && decibels <= 20) {
		return errors.New("it must be name=decibels, more than 0 and up to 20")
	}
	o.louder[name] = decibels
	return nil
}

// withParent ends everything when the process that started this one is gone. On a Mac that is the keeper of iogridd,
// and it may have been killed before it could end us. Nobody waits for an answer then.
func withParent(parent int, end func()) {
	for os.Getppid() == parent {
		time.Sleep(time.Second)
	}
	end()
}

func withHealth(e http.Handler) http.Handler {
	m := http.NewServeMux()
	m.Handle("/", e)
	m.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	return m
}

// refuse answers in OpenAI's form.
func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
}

// failed logs what went wrong. what is ours, and err never has a word of the customer in it.
func failed(w http.ResponseWriter, what string, err error) {
	log.Printf("%s: %v", what, err)
	refuse(w, http.StatusInternalServerError, what)
}
