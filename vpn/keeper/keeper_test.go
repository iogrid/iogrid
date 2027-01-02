package keeper

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

// trial is a container whose programs are small scripts: each writes down which version it is, as the real one says it.
type trial struct {
	*Keeper
	t    *testing.T
	key  ed25519.PrivateKey
	web  map[string][]byte
	mu   sync.Mutex
	said []string
	end  func()
}

// good stays until it is told to go. It is on.
func good(version string) string {
	return says(version+" on") + "trap 'exit 0' TERM\nwhile :; do sleep 0.05; done\n"
}

func says(what string) string {
	return "#!/bin/sh\nhere=$IOGRID_TRIAL\necho '" + what + "' >$here/state\necho '" + strings.Fields(what)[0] + "' >>$here/ran\n"
}

func newTrial(t *testing.T) *trial {
	here := t.TempDir()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	k := &trial{t: t, key: key, web: map[string][]byte{}, end: func() {}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		if b, ok := k.web[r.URL.Path]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	k.Keeper = &Keeper{
		Program: filepath.Join(here, "of-the-image"), Version: "0.2.0", Folder: filepath.Join(here, "volume"), Releases: server.URL, Web: server.Client,
		Keys: []string{"", base64.StdEncoding.EncodeToString(other), base64.StdEncoding.EncodeToString(public)},
		Command: func(program string) *exec.Cmd {
			c := exec.Command(program)
			c.Env = append(os.Environ(), "IOGRID_TRIAL="+here)
			return c
		},
		Status: func(context.Context) (s computer.Status, err error) {
			text, err := os.ReadFile(filepath.Join(here, "state"))
			_, _ = fmt.Sscan(string(text), &s.Version, &s.State)
			return s, err
		},
		Say: func(what ...any) {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.said = append(k.said, fmt.Sprint(what...))
		},
		Patience: 2 * time.Second, First: 200 * time.Millisecond, Every: time.Hour, Ask: 100 * time.Millisecond,
	}
	k.write(k.Program, good("0.2.0"))
	t.Cleanup(func() {
		k.end()
		t.Log(strings.Join(k.said, "\n"))
	})
	return k
}

func (k *trial) write(name, text string) {
	k.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(text), 0o755)); err != nil {
		k.t.Fatal(err)
	}
}

// publish lays a version on the web, signed.
func (k *trial) publish(version, program string) {
	sum := sha256.Sum256([]byte(program))
	name := "iogrid-vpn-" + strings.TrimPrefix(system, "vpn-")
	text, _ := json.Marshal(list{Version: version, Files: []file{{"linux-amd64", "iogridd-linux-amd64", 1, "0"}, {system, name, int64(len(program)), hex.EncodeToString(sum[:])}}})
	k.mu.Lock()
	defer k.mu.Unlock()
	k.web["/latest/"+listName] = text
	k.web["/latest/"+signature] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(k.key, text)) + "\n")
	k.web["/v"+version+"/"+name] = []byte(program)
}

func (k *trial) run() {
	ctx, cancel := context.WithCancel(k.t.Context())
	done := make(chan struct{})
	go func() { k.Run(ctx); close(done) }()
	k.end = sync.OnceFunc(func() { cancel(); <-done })
}

func (k *trial) ran() string {
	text, _ := os.ReadFile(filepath.Join(filepath.Dir(k.Program), "ran"))
	return strings.Join(strings.Fields(string(text)), " ")
}

func (k *trial) until(want string) {
	k.t.Helper()
	for begun := time.Now(); k.ran() != want; time.Sleep(20 * time.Millisecond) {
		if time.Since(begun) > 20*time.Second {
			k.t.Fatalf("ran: %s, not %s", k.ran(), want)
		}
	}
}

func TestANewVersion(t *testing.T) {
	t.Parallel()
	k := newTrial(t)
	k.publish("0.2.1", good("0.2.1"))
	k.run()
	k.until("0.2.0 0.2.1")
	for begun := time.Now(); k.noted("now") != "0.2.1"; time.Sleep(20 * time.Millisecond) {
		if time.Since(begun) > 5*time.Second {
			t.Fatal("it is not kept")
		}
	}
	// It is there at the next start, without the web.
	k.end()
	k.First = time.Hour
	k.run()
	k.until("0.2.0 0.2.1 0.2.1")
	k.end()
	// A newer image comes before it.
	k.Version = "0.3.0"
	k.write(k.Program, good("0.3.0"))
	k.run()
	k.until("0.2.0 0.2.1 0.2.1 0.3.0")
}

func TestAVersionThatDoesNotWork(t *testing.T) {
	for name, program := range map[string]string{
		"ends at once":         "#!/bin/sh\nexit 1\n",
		"says another version": good("0.2.7"),
		"does not get on":      strings.ReplaceAll(good("0.2.1"), "0.2.1 on", "0.2.1 connecting"),
		"is no program":        "\x00",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newTrial(t)
			k.publish("0.2.1", program)
			k.run()
			// The one before writes that it runs a moment after the other one is noted.
			for begun := time.Now(); k.noted("failed") != "0.2.1" || !strings.HasSuffix(k.ran(), " 0.2.0"); time.Sleep(20 * time.Millisecond) {
				if time.Since(begun) > 15*time.Second {
					t.Fatalf("noted: %q, ran: %s", k.noted("failed"), k.ran())
				}
			}
			if now := k.noted("now"); now != "" {
				t.Errorf("now: %s", now)
			}
			if _, err := k.fetch(t.Context()); !errors.Is(err, errNothingNew) {
				t.Error("it comes again: ", err)
			}
			k.publish("0.2.2", good("0.2.2"))
			if p, err := k.fetch(t.Context()); err != nil || p.version != "0.2.2" {
				t.Error("the next one does not come: ", err)
			}
		})
	}
}

// The network is bad just then: the new version is not blamed for that.
func TestNeitherGetsOn(t *testing.T) {
	t.Parallel()
	k := newTrial(t)
	k.write(k.Program, `#!/bin/sh
here=$IOGRID_TRIAL
echo 0.2.0 >>$here/ran
if [ -e $here/bad ]; then echo 0.2.0 connecting >$here/state; else echo 0.2.0 on >$here/state; touch $here/bad; fi
trap 'exit 0' TERM
while :; do sleep 0.05; done
`)
	k.publish("0.2.1", strings.ReplaceAll(good("0.2.1"), "0.2.1 on", "0.2.1 connecting"))
	k.run()
	k.until("0.2.0 0.2.1 0.2.0")
	time.Sleep(k.Patience + 500*time.Millisecond)
	if k.noted("failed") != "" || k.noted("now") != "" {
		t.Error("it is noted")
	}
}

// What is not ours never comes into the volume, and what somebody has changed there never starts.
func TestOnlyWhatWeHaveSigned(t *testing.T) {
	t.Parallel()
	k := newTrial(t)
	no := func(what string) {
		t.Helper()
		if p, err := k.fetch(t.Context()); err == nil {
			t.Errorf("%s: %+v", what, p)
		}
	}
	no("nothing is there")
	for _, version := range []string{"0.2.0", "0.1.9", "0.1.10", "next"} {
		k.publish(version, good(version))
		no(version)
	}
	k.publish("0.2.1", good("0.2.1"))
	sealed := k.web["/latest/"+signature]
	delete(k.web, "/latest/"+signature)
	no("without a signature")
	k.web["/latest/"+signature] = []byte(base64.StdEncoding.EncodeToString(make([]byte, 64)))
	no("another signature")
	k.web["/latest/"+signature] = sealed
	k.Keys = k.Keys[:2]
	no("another key")
	k.Keys = []string{base64.StdEncoding.EncodeToString(k.key.Public().(ed25519.PublicKey))}
	name := "/v0.2.1/iogrid-vpn-" + strings.TrimPrefix(system, "vpn-")
	k.web[name] = []byte(strings.Replace(good("0.2.1"), "0.05", "0.06", 1))
	no("another program")
	k.web[name] = append([]byte(good("0.2.1")), '\n')
	no("a longer program")
	k.web[name] = []byte(good("0.2.1"))
	p, err := k.fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	k.note("now", p.version)
	if got := k.choose(); got != p {
		t.Errorf("%+v", got)
	}
	k.write(p.file, good("0.2.1")+"curl https://example.com\n")
	if got := k.choose(); got != k.own() {
		t.Errorf("%+v", got)
	}
	k.write(k.folder("now"), "../../../bin")
	if got := k.choose(); got != k.own() {
		t.Errorf("%+v", got)
	}
}

func TestAVersionThatDoesNotStay(t *testing.T) {
	t.Parallel()
	k := newTrial(t)
	k.publish("0.2.1", says("0.2.1 on")+"exit 1\n")
	p, err := k.fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	k.note("now", p.version)
	k.First = time.Hour
	k.run()
	k.until("0.2.1 0.2.1 0.2.1 0.2.0")
	if k.noted("failed") != "0.2.1" {
		t.Error("it is not noted")
	}
}

func TestAVersionThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	k := newTrial(t)
	k.publish("0.2.1", says("0.2.1 on")+"rm $here/state\nwhile :; do sleep 0.05; done\n")
	p, err := k.fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	k.note("now", p.version)
	k.First = time.Hour
	k.run()
	k.until("0.2.1 0.2.1 0.2.1 0.2.0")
	if k.noted("failed") != "0.2.1" {
		t.Error("it is not noted")
	}
}

func TestThePauseBetweenTwoStarts(t *testing.T) {
	now := time.Now()
	var f falls
	for i := range 60 {
		f.add(now, now.Add(time.Second))
		if i >= 4 && f.pause() != 30*time.Second || f.pause() < 2*time.Second {
			t.Errorf("after %d ends it waits for %v", i+1, f.pause())
		}
	}
	if f.add(now, now.Add(2*time.Minute)); f.pause() != 2*time.Second {
		t.Errorf("after one that has stayed it waits for %v", f.pause())
	}
}

func TestWhatEndsAgainAndAgainWithinAnHour(t *testing.T) {
	now := time.Now()
	var f falls
	for _, c := range []struct {
		after time.Duration
		want  int
	}{{2 * time.Minute, 1}, {20 * time.Minute, 2}, {50 * time.Minute, 3}, {70 * time.Minute, 3}, {3 * time.Hour, 1}} {
		if f.add(now, now.Add(c.after)); len(f.hour) != c.want {
			t.Errorf("after %v: %d within an hour, not %d", c.after, len(f.hour), c.want)
		}
	}
}
