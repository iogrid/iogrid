package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// WHOLE=1 SHORT=agent: a program uses the phone with our tool "iogrid phone", which lies beside this one. It is the tool that everybody has, and
// a small service of this machine that has only this phone. So the times are those of the phone and of the tool; over the internet the way to our
// service and back comes on top, a few times for each command. With WEB=1 also a web page.
type agent struct {
	*trial
	its        *owned
	v          *visit
	tool, home string // its program and its own folder
	*httptest.Server
	paused chan bool
}

const agentsPhone = "0123456789abcdef0123456789abcdef"

func (t *trial) agent(o ofOwner, its *owned) error {
	tool, err := filepath.Abs(filepath.Join(t.apps, "iogrid"))
	if err != nil {
		return err
	}
	v, err := its.opens(its.first, its.second)
	if err != nil {
		return err
	}
	a := &agent{trial: t, its: its, v: v, tool: tool, paused: make(chan bool, 1)}
	if a.home, err = os.MkdirTemp("", "agent"); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(a.home) }()
	a.Server = httptest.NewServer(http.HandlerFunc(a.serve))
	defer a.Close()
	hasTexts := slices.Contains(o.buttons(), "back") // an Android

	a.runs(0, "Trial", "list")
	a.runs(4, "opens it", "look", "Trial")
	a.runs(0, "is open", "open", "Trial")
	a.runs(0, "picture:", "look", "Trial", "--out", a.file("home"))
	if hasTexts {
		a.runs(0, `"Keeper"`, "look", "Trial")
		a.runs(5, "nothing was tapped", "tap", "Trial", "--text", "No such text")
		a.runs(0, "tapped", "tap", "Trial", "--text", "Keeper", "--look", a.file("app"))
	} else {
		a.runs(7, "gives no texts", "look", "Trial")
		x, y, err := o.icon(v)
		if err != nil {
			return err
		}
		a.runs(0, "tapped", "tap", "Trial", fmt.Sprintf("%.3f", x), fmt.Sprintf("%.3f", y), "--look", a.file("app"))
	}
	t.verdict(soon(20*time.Second, func() bool { return len(found(v.says())) > 0 }), "the app opens at the finger of the program")
	v.finds("and it is a new one", map[string]string{"sign-in": "NEW", "database": "ok", "touches": "0"})

	// Its picture on an Android never stands still. Nobody else waits for a look: what a visitor sees and does goes on.
	before, begun := v.gap(v.from), time.Now()
	looked := make(chan bool)
	go func() {
		defer close(looked)
		for i := range 5 {
			a.runs(0, "picture:", "look", "Trial", "--out", a.file(fmt.Sprintf("while-it-moves-%d", i+1)))
		}
	}()
	for running := true; running; {
		v.tap(1)
		select {
		case <-looked:
			running = false
		case <-time.After(300 * time.Millisecond):
		}
	}
	gap := v.gap(begun)
	t.verdict(gap < 2*time.Second, "the film goes on during five looks: at most %.2f s without a picture, before that %.2f s", gap.Seconds(), before.Seconds())

	touches := v.touches() // nothing touches it after this
	a.runs(0, "pressed home", "key", "Trial", "home")
	t.verdict(soon(10*time.Second, o.atHome), "the key home leads to the home screen")
	if hasTexts { // Android would lose letters, and open its search with one of them
		a.runs(5, "so nothing was typed", "type", "Trial", "hello")
		t.verdict(o.atHome(), "a text without a field does nothing")
	}
	a.runs(7, "", "start", "Trial", "org.example.none")
	a.runs(7, a.its.second.ID, "start", "Trial", "No such app")
	a.runs(0, "started", "start", "Trial", its.second.Name, "--look", a.file("second"))
	t.verdict(soon(10*time.Second, func() bool { return !o.atHome() }), "an app opens by its name")
	if hasTexts {
		a.runs(5, "tap a field first", "type", "Trial", "hello")
		a.runs(0, "tapped", "tap", "Trial", "--text", "Write here")
		a.runs(0, "the keyboard is open, from 0.", "look", "Trial", "--out", a.file("keyboard"))
		a.runs(0, "typed 5 characters\n", "type", "Trial", "hello")
		a.runs(0, `"hello and  a space"`, "type", "Trial", " and  a space", "--look", "-")
		a.runs(0, "emptied the field", "key", "Trial", "clear", "--look", a.file("empty"))
		a.runs(0, "typed 14 characters\n", "type", "Trial", "me@example.org")
		a.runs(0, `"you@example.org"`, "type", "Trial", "--clear", "you@example.org", "--look", "-")
		a.runs(0, "", "start", "Trial", "com.android.settings", "--look", a.file("settings"))
		a.runs(0, "swiped", "swipe", "Trial", "up", "--look", a.file("settings-further-down"))
		a.runs(0, "pressed back", "key", "Trial", "back")
	} else {
		a.runs(7, "no button back", "key", "Trial", "back")
		a.runs(7, "Select All", "key", "Trial", "clear")
	}

	// What a program does most: it touches something and looks at what has become of it. Not in our own app, whose picture never stands still.
	a.runs(0, "started", "start", "Trial", map[bool]string{true: its.second.ID, false: "com.apple.Preferences"}[hasTexts])
	var times []time.Duration
	for range 10 {
		what := []string{"tap", "Trial", "0.5", "0.12", "--look", a.file("a-tap-and-a-look")}
		if hasTexts {
			what = []string{"tap", "Trial", "--text", "Write here", "--look", a.file("a-tap-and-a-look")}
		}
		if code, said, took := a.does(what...); code != 0 {
			t.verdict(false, "a tap and a look: exit %d: %s", code, said)
		} else {
			times = append(times, took)
		}
	}
	slices.Sort(times)
	if len(times) > 0 {
		t.verdict(times[len(times)/2] < 3*time.Second, "a tap and a look take %.2f s, from %.2f to %.2f s", times[len(times)/2].Seconds(), times[0].Seconds(), times[len(times)-1].Seconds())
	}
	if p, ok := o.(webs); ok && os.Getenv("WEB") != "" {
		if err := a.browses(p, hasTexts); err != nil {
			return err
		}
	}

	a.runs(0, "", "start", "Trial", its.first.ID)
	from := time.Now()
	a.runs(0, "is paused", "pause", "Trial")
	select {
	case <-a.paused:
	default:
		t.verdict(false, "the service has heard of no pause")
	}
	t.verdict(v.over(from) == nil && strings.HasPrefix(t.service.Done(), `{"last_save":`), "it is saved: %s", t.service.Done())
	a.runs(4, "opens it", "look", "Trial")

	fmt.Println("--- and opened again")
	if v, err = its.opens(its.first, its.second); err != nil {
		return err
	}
	its.finds(v, "it is as the program has left it", "touches", touches)
	if err := v.close(); err != nil {
		return err
	}
	return t.newest("phone.data")
}

// file is the picture that a look writes, for somebody to look at.
func (a *agent) file(name string) string {
	folder, _ := filepath.Abs(filepath.Join(a.results, "pictures"))
	_ = os.MkdirAll(folder, 0o755)
	return filepath.Join(folder, "agent-"+name+".jpg")
}

func (a *agent) does(args ...string) (code int, said string, took time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.tool, append([]string{"phone"}, args...)...)
	cmd.Env = append(os.Environ(), "IOGRID_BUILD_URL="+a.URL, "IOGRID_API_KEY=key-of-the-trial", "XDG_STATE_HOME="+a.home)
	begun := time.Now()
	out, err := cmd.CombinedOutput()
	took = time.Since(begun)
	if cmd.ProcessState == nil {
		return -1, fmt.Sprint(err), took
	}
	return cmd.ProcessState.ExitCode(), string(out), took
}

// runs wants this exit code and these words.
func (a *agent) runs(want int, words string, args ...string) {
	code, said, took := a.does(args...)
	a.verdict(code == want && strings.Contains(said, words), "iogrid phone %s: exit %d in %.2f s", strings.Join(args, " "), code, took.Seconds())
	fmt.Println("     " + strings.ReplaceAll(strings.TrimSpace(said), "\n", "\n     "))
}

// serve is our service, as far as the tool asks it.
func (a *agent) serve(w http.ResponseWriter, r *http.Request) {
	kind := map[bool]string{true: "ios", false: "android"}[runtime.GOOS == "darwin" || os.Getenv("STAY_PHONE") == "darwin"]
	switch phone := "/v1/phones/" + agentsPhone; r.Method + " " + r.URL.Path {
	case "GET /v1/phones":
		var apps []map[string]string
		for _, one := range []wanted{a.its.first, a.its.second} {
			apps = append(apps, map[string]string{"app": one.Name, "app_id": one.ID})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"phones": []any{map[string]any{"id": agentsPhone, "name": "Trial", "platform": kind, "state": "running", "apps": apps}}})
	case "POST " + phone + "/open":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"opening","viewer_key":"pass-of-the-trial"}`)
	case "POST " + phone + "/pause":
		_ = a.v.conn.Load().Close(websocket.StatusNormalClosure, "")
		a.paused <- true
		w.WriteHeader(http.StatusNoContent)
	case "GET /v1/demos/opening/view":
		a.view(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// view is the relay for the one who has the phone in hand: the newest one.
func (a *agent) view(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	if _, raw, err := conn.Read(r.Context()); err != nil || !bytes.Contains(raw, []byte("pass-of-the-trial")) {
		return
	}
	a.v.mu.Lock()
	hello := a.v.hello
	a.v.mu.Unlock()
	for _, one := range [][]byte{hello, []byte(`{"t":"state","state":"running"}`)} {
		if err := conn.Write(r.Context(), websocket.MessageText, one); err != nil {
			return
		}
	}
	a.v.page.Store(conn)
	a.v.send(`{"t":"keyframe"}`)
	defer a.v.page.CompareAndSwap(conn, nil)
	for {
		kind, raw, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		if err := a.v.conn.Load().Write(r.Context(), kind, raw); err != nil && !errors.Is(err, context.Canceled) {
			a.say("a message of the tool does not arrive: %v", err)
		}
	}
}

// browses: a web page by its address, with a button and a field for a password.
func (a *agent) browses(p webs, hasTexts bool) error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := p.reaches(port); err != nil {
		return err
	}
	pressed := make(chan bool, 10)
	site := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pressed" {
			pressed <- true
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><meta name="viewport" content="width=device-width"><title>A page</title><h1>A page of this machine</h1>
<p><input type="password" aria-label="Password" value="never-said"><p><a href="/pressed"><button>Press me</button></a>`)
	})}
	go func() { _ = site.Serve(l) }()
	defer func() { _ = site.Close() }()
	a.runs(0, "opened the link", "link", "Trial", fmt.Sprintf("http://127.0.0.1:%d/", port), "--look", a.file("a-web-page"))
	if !hasTexts {
		return nil
	}
	var said string
	is := soon(20*time.Second, func() bool {
		_, said, _ = a.does("look", "Trial")
		return strings.Contains(said, "A page of this machine")
	})
	a.verdict(is, "a look has the texts of the web page:\n%s", said)
	a.verdict(!strings.Contains(said, "never-said"), "and not what is in the field for a password")
	a.verdict(regexp.MustCompile(`button .*"Press me"`).MatchString(said), "and its button")
	a.runs(0, "tapped", "tap", "Trial", "--text", "Press me")
	a.verdict(soon(10*time.Second, func() bool { return len(pressed) > 0 }), "the page gets the tap")
	return nil
}
