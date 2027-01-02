// Command iogrid-vpn takes the programs of a computer on the road into the internet from its owner's computer at home.
//
//	iogrid-vpn join <code>       once, with the code from the owner's page
//	iogrid-vpn up                until it is ended with Ctrl-C
//
// This needs no administrator and changes nothing in the system: a browser or another program is told to use the address
// 127.0.0.1:1080, as SOCKS5 or as HTTP proxy.
//
// It is also the VPN for a whole computer, out through another one of the ioGrid network: computer.go. And it adds the parts
// with which a computer earns: earn.go.
package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/inside"
	"github.com/iogrid/iogrid/vpn/way"
)

// state is what this computer remembers. Its key and its credential are in it, so the file is for its owner only.
type state struct {
	Server     string            `json:"server"`
	Device     string            `json:"device"`
	Credential string            `json:"credential"`
	Key        []byte            `json:"key"`
	Homes      map[string][]byte `json:"homes"`
	file       string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		if !errors.Is(err, errSaid) {
			fmt.Fprintln(os.Stderr, "iogrid-vpn:", err)
		}
		os.Exit(1)
	}
}

// errSaid: whoever has asked has read already what is wrong.
var errSaid = errors.New("it was said")

var usage = `iogrid-vpn join <code>       once, with the code from your page: the way home from the road
  iogrid-vpn up                until it is ended with Ctrl-C
` + computerUsage + earnUsage

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "earn" {
		return earning(ctx, args[1:], os.Stdin, out)
	}
	if isOne, err := whole(ctx, args, out); isOne {
		return err
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	folder, _ := os.UserConfigDir()
	file := flags.String("state", filepath.Join(folder, "iogrid-vpn", "state.json"), "where this computer remembers its key")
	switch args[0] {
	case "join":
		host, _ := os.Hostname()
		server := flags.String("server", "https://api.iogrid.org", "the address of the service")
		name := flags.String("name", host, "how the owner's page calls this computer")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 1 {
			return errors.New(usage)
		}
		if err := join(ctx, *server, *name, flags.Arg(0), *file); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "This computer has joined. Now: iogrid-vpn up")
		return err
	case "up":
		listen := flags.String("listen", "127.0.0.1:1080", "the address for the programs of this computer")
		home := flags.String("home", "", "which computer at home, if there are several")
		wordy := flags.Bool("v", false, "tell more")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return up(ctx, *file, *listen, *home, *wordy, out)
	}
	return errors.New(usage)
}

func join(ctx context.Context, server, name, code, file string) error {
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("this computer has joined already; to join again, remove %s", file)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"code": code, "name": name, "public_key": key.PublicKey().Bytes()})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(server, "/")+"/v1/vpn/devices", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusCreated:
	case http.StatusNotFound:
		return errors.New("this code is not known: a code works once, for ten minutes")
	case http.StatusConflict:
		return errors.New("there are too many devices already; remove one on your page first")
	default:
		return fmt.Errorf("the service answers %s", resp.Status)
	}
	s := state{Server: server, Key: key.Bytes(), Homes: map[string][]byte{}, file: file}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&s); err != nil || s.Credential == "" {
		return errors.New("the service answers something else than expected")
	}
	return s.save()
}

func (s *state) save() error {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	folder := filepath.Dir(s.file)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(folder, "state-*") // for its owner only
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return os.Rename(f.Name(), s.file)
}

// knows remembers the key of a home at the first time, and wants the same one from then on.
func (s *state) knows(home string, key []byte) bool {
	if known, ok := s.Homes[home]; ok {
		return subtle.ConstantTimeCompare(known, key) == 1
	}
	if s.Homes == nil {
		s.Homes = map[string][]byte{}
	}
	s.Homes[home] = key
	return s.save() == nil
}

func up(ctx context.Context, file, listen, home string, wordy bool, out io.Writer) error {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("this computer has not joined yet: iogrid-vpn join <code>")
	}
	s := state{file: file}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &s); err != nil || len(s.Key) != 32 {
		return fmt.Errorf("%s cannot be read", file)
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	level := slog.LevelWarn
	if wordy {
		level = slog.LevelDebug
	}
	n, err := inside.New(way.Device, way.Home, way.MTU)
	if err != nil {
		return err
	}
	states := make(chan way.Status, 64)
	tunnel, err := way.Start(way.Config{Server: s.Server, Credential: s.Credential, Key: [32]byte(s.Key), HomeID: home, Watch: true,
		Knows: s.knows, Log: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})),
		Changed: func(is way.Status) {
			select {
			case states <- is:
			default:
			}
		}}, n)
	if err != nil {
		return err
	}
	defer tunnel.Close()
	ended := make(chan error, 1)
	go func() {
		ended <- inside.Proxy(listener, func(ctx context.Context, network, address string) (net.Conn, error) {
			select {
			case <-tunnel.Ready():
				return n.DialContext(ctx, network, address)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	if _, err := fmt.Fprintf(out, "For the programs of this computer: %s (SOCKS5 and HTTP)\n", listener.Addr()); err != nil {
		return err
	}
	last := ""
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-ended:
			return err
		case is := <-states:
			line, final := sentence(is)
			if line != last {
				if _, err := fmt.Fprintln(out, line); err != nil {
					return err
				}
				last = line
			}
			if final {
				return errors.New("it has ended")
			}
		}
	}
}

// sentence tells the state to a person; final: it does not get better by waiting.
func sentence(s way.Status) (line string, final bool) {
	switch s.Problem {
	case "removed":
		return "This computer has been removed from your account. It can join again with a new code.", true
	case "other_key":
		return "The computer at home is not the one of the first time. If you have set it up anew, let this one join again with a new code.", true
	case "refused":
		return "The computer at home does not know this one any more. It can join again with a new code.", true
	case "not_offered":
		return "We may not offer this VPN in the country where the computer at home stands.", true
	case "which_home":
		return "There are several computers at home. Choose one with -home.", true
	case "home_away":
		return "The computer at home is not there. This goes on as soon as it is.", false
	case "home_off":
		return "The VPN is switched off at home. This goes on as soon as it is switched on.", false
	case "no_direct_way":
		return "There is no direct line between these two networks. This goes on as soon as there is one.", false
	}
	switch {
	case s.Direct:
		return "Connected, straight to the computer at home.", false
	case s.Connected && s.Server:
		return "The straight way to the computer at home is gone. It is looked for again.", false
	case s.Connected:
		return "The network is gone. This goes on as soon as there is one.", false
	}
	return "Connecting.", false
}
