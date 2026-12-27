// demo-device shows an iPhone app to a visitor in a browser. It runs on a Mac, in a virtual machine
// that is there for one demo: it starts a simulated iPhone, installs the app, sends the screen as
// H.264 and gives the visitor's touches and keys to the phone. The other end is demo-gateway; the
// contract is docs/contracts/demo-v1.
//
// It takes everything from the environment: DEMO_URL, DEMO_DEVICE_KEY, DEMO_APP, DEMO_SECONDS, for an Android phone
// DEMO_SIZE, and for a phone that stays PHONE_DATA_URL and PHONE_KEY (docs/contracts/phones-v1).
// The maker of the app can read what it logs, so it never logs what a visitor does.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// grace is how much longer than the demo this program can run.
var grace = 60 * time.Second // another one in tests

// besides is the folder with what belongs to this program, when that is not its own. Only a test has one.
var besides string

func main() {
	if len(os.Args) > 1 && os.Args[1] == keep.Word { // as root, for the data of a phone
		os.Exit(keep.Helper(os.Args[2:]))
	}
	log.SetFlags(0)
	log.SetPrefix("demo ")
	if len(os.Args) == 3 && os.Args[1] == "--programs" { // no phone: it makes what programs.lock is about
		program, err := os.Executable()
		if err == nil {
			err = makeReady(context.Background(), filepath.Dir(program), os.Args[2])
		}
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := start(); err != nil {
		log.Fatal(err)
	}
}

func start() error {
	address, phoneKey := os.Getenv("PHONE_DATA_URL"), os.Getenv("PHONE_KEY")
	if err := os.Unsetenv("PHONE_KEY"); err != nil { // as the other key
		return err
	}
	s, seconds, err := fromEnvironment()
	if err != nil {
		return err
	}
	if s.work, err = os.MkdirTemp("", "demo-"); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(s.work) }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if s.kept, err = newStay(address, phoneKey, s.work, ctx.Done()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, until(seconds))
	defer cancel()
	d := newDemo(s)
	if strings.HasSuffix(s.app, ".apk") {
		if err := d.forAndroid(); err != nil {
			return err
		}
	}
	return d.run(ctx)
}

func until(seconds int) time.Duration { return time.Duration(seconds)*time.Second + grace }

func fromEnvironment() (settings, int, error) {
	s := settings{url: os.Getenv("DEMO_URL"), key: os.Getenv("DEMO_DEVICE_KEY"), app: os.Getenv("DEMO_APP"), size: os.Getenv("DEMO_SIZE"),
		first: 20 * time.Second}
	// No program that is started from here gets the key.
	if err := os.Unsetenv("DEMO_DEVICE_KEY"); err != nil {
		return s, 0, err
	}
	// A job of the system has no language, and then pbcopy takes every "ü" for two other letters.
	if err := os.Setenv("LC_ALL", "en_US.UTF-8"); err != nil {
		return s, 0, err
	}
	if s.key == "" {
		return s, 0, errors.New("DEMO_DEVICE_KEY is not set")
	}
	u, err := url.Parse(s.url)
	if err != nil || u.Host == "" {
		return s, 0, errors.New("DEMO_URL is no address")
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "wss" && (u.Scheme != "ws" || ip == nil || !ip.IsLoopback()) {
		return s, 0, errors.New("DEMO_URL has to begin with wss://")
	}
	if s.whole, err = newWhole(os.Getenv("DEMO_HOME"), os.Getenv("DEMO_APPS"), s.app); err != nil {
		return s, 0, err
	}
	if info, err := os.Stat(s.app); s.whole == nil && (err != nil || !info.Mode().IsRegular()) { // newWhole has looked at those of a whole phone
		return s, 0, fmt.Errorf("DEMO_APP: there is no app at %q", s.app)
	}
	seconds, err := strconv.Atoi(os.Getenv("DEMO_SECONDS"))
	if err != nil || seconds <= 0 {
		return s, 0, errors.New("DEMO_SECONDS is no number of seconds")
	}
	program, err := os.Executable()
	if err != nil {
		return s, 0, err
	}
	s.sources = filepath.Dir(program)
	if besides != "" {
		s.sources = besides
	}
	s.reports = "build" // where an order looks for its results
	return s, seconds, nil
}
