package directly

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/direct"
	"github.com/iogrid/iogrid/coordinator/direct/meet"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

const (
	aKey      = "a-key-of-a-customer-for-tests"
	another   = "a-key-of-somebody-else-tests"
	ours      = "ioGrids-own"
	theirs    = "a-workspace"
	program   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	withModel = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	gone      = "dead0000000000000000000000000000" // a run that the made-up home does not have
	without   = "cccccccccccccccccccccccccccccccc"
	model     = "gemma-4-e2b"
)

// world is what is around the direct way: the customers, their programs and one line, which leads to a real home if
// there is one.
type world struct {
	t       *testing.T
	line    string       // of the home, as host:port
	asked   atomic.Int32 // requests that went over the line
	revoked atomic.Bool
	away    atomic.Bool // who knows the keys
	direct  *Direct
	url     string
}

func (w *world) Validate(_ context.Context, key string) (auth.Identity, error) {
	switch {
	case w.away.Load():
		return auth.Identity{}, errAway
	case key == aKey && !w.revoked.Load():
		return auth.Identity{WorkspaceID: theirs, UserID: "u", KeyName: "ci"}, nil
	case key == another:
		return auth.Identity{WorkspaceID: "of-somebody-else", UserID: "v", KeyName: "ci"}, nil
	}
	return auth.Identity{}, auth.ErrInvalidKey
}

var errAway = errors.New("who knows the keys does not answer")

func (w *world) Ready(_ context.Context, workspace, id string) ([]programs.Run, error) {
	switch {
	case workspace == theirs && id == without:
		return nil, programs.ErrNoPort
	case workspace == theirs && id == program:
		return []programs.Run{{ID: strings.Repeat("1", 32), ProviderID: "a-computer"}}, nil
	case workspace == ours && id == withModel:
		return []programs.Run{{ID: strings.Repeat("2", 32), ProviderID: "a-computer"}}, nil
	}
	return nil, programs.ErrNotFound
}

func (*world) Alive(string) bool                     { return true }
func (*world) Await(context.Context, ...string) bool { return true }
func (*world) From(string) netip.Addr                { return netip.MustParseAddr("127.0.0.1") }
func (w *world) overLine() http.RoundTripper         { return lineOf }
func (w *world) request(path string) (string, string) {
	return http.MethodPost, "http://" + w.line + path
}

var lineOf = func() *http.Transport {
	t := &http.Transport{Protocols: new(http.Protocols)}
	t.Protocols.SetUnencryptedHTTP2(true)
	return t
}()

func (w *world) Do(ctx context.Context, _, run string, r *http.Request) (*http.Response, error) {
	w.asked.Add(1)
	out := line.ForProgram(ctx, r)
	out.URL.Host, out.URL.Path, out.URL.RawPath = w.line, line.RunPath(run, r.URL.Path), ""
	return w.overLine().RoundTrip(out)
}

func (w *world) Open(ctx context.Context, _, run string, up io.Reader) (io.ReadCloser, error) {
	method, url := w.request(line.DirectPath(run))
	r, err := http.NewRequestWithContext(ctx, method, url, up)
	if err != nil {
		return nil, err
	}
	answer, err := w.overLine().RoundTrip(r)
	if err != nil {
		return nil, err
	}
	return answer.Body, nil
}

func newWorld(t *testing.T, l *ledger) *world {
	t.Helper()
	w := &world{t: t, line: "127.0.0.1:9"}
	log := slog.New(slog.DiscardHandler)
	w.direct = New(Options{Logger: log, Customers: w, Directory: w, Line: w, Stun: nil})
	w.direct.ServeAI(ai.New(ai.Options{
		Logger: log, Customers: w, Directory: w, Lines: w, Ledger: l, Workspace: ours,
		Programs: map[string][]string{model: {withModel}, "whisper-small.en": {withModel}},
		Computer: func(context.Context, string) (ai.Computer, error) {
			return ai.Computer{Owner: "the-owner", Checked: true}, nil
		},
	}), l)
	r := chi.NewRouter()
	w.direct.Mount(r)
	s := httptest.NewServer(r)
	t.Cleanup(func() { s.CloseClientConnections(); s.Close(); w.direct.Close() })
	w.url = s.URL
	return w
}

// home starts a real home, with a program behind it that is made up (daemon/crates/direct/examples).
func (w *world) home() {
	w.t.Helper()
	path := os.Getenv("IOGRID_MADE_UP_HOME")
	if path == "" {
		w.t.Skip("IOGRID_MADE_UP_HOME is not set: it is the home of daemon/crates/direct/examples")
	}
	home := exec.Command(path)
	input, _ := home.StdinPipe() // it ends with this
	said, err := home.StdoutPipe()
	if err == nil {
		err = home.Start()
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = input.Close(); _ = home.Wait() })
	first, err := bufio.NewReader(said).ReadString('\n')
	if err != nil {
		w.t.Fatal(err)
	}
	w.line = strings.Fields(first)[0]
}

// connect is a customer's end. It returns how it ends.
func (w *world) connect(path, key, model string) (*direct.End, <-chan error) {
	w.t.Helper()
	end, err := direct.New(direct.Config{URL: w.url + path, Header: http.Header{"Authorization": {"Bearer " + key}}, Model: model, Version: "test"})
	if err != nil {
		w.t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var all sync.WaitGroup
	over := make(chan error, 1)
	all.Go(func() { over <- end.Run(ctx) })
	w.t.Cleanup(func() { stop(); all.Wait() })
	return end, over
}

func (w *world) isDirect(end *direct.End) {
	w.t.Helper()
	w.soon("there is no direct way", func() bool {
		all := end.Nearest()
		return len(all) > 0 && all[0].Now() != nil && all[0].Now().Way == direct.ByDirect
	})
}

func (w *world) soon(what string, is func() bool) {
	w.t.Helper()
	for began := time.Now(); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Since(began) > 15*time.Second {
			w.t.Fatal(what)
		}
	}
}

// Who has no key, or asks for what belongs to somebody else, is told nothing about any computer.
func TestWhoMayCome(t *testing.T) {
	w := newWorld(t, newLedger(0))
	for _, c := range []struct {
		path, key string
		status    int
	}{
		{"/v1/programs/" + program + "/direct", "", http.StatusUnauthorized},
		{"/v1/programs/" + program + "/direct", "a-wrong-key", http.StatusUnauthorized},
		{"/v1/programs/" + program + "/direct", another, http.StatusNotFound},
		{"/v1/programs/" + without + "/direct", aKey, http.StatusNotFound},
		{"/v1/programs/" + withModel + "/direct", aKey, http.StatusNotFound}, // the model's program is ours
		{"/v1/programs/" + program + "/direct", aKey, http.StatusBadRequest}, // no WebSocket
		{"/v1/ai/direct", "", http.StatusUnauthorized},
		{"/v1/ai/direct", aKey, http.StatusBadRequest},
	} {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, w.url+c.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.key != "" {
			r.Header.Set("Authorization", "Bearer "+c.key)
		}
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if _ = answer.Body.Close(); answer.StatusCode != c.status {
			t.Errorf("%s with %q: %d, want %d", c.path, c.key, answer.StatusCode, c.status)
		}
	}
	// A model that nobody offers, and one whose use a computer cannot count.
	for _, name := range []string{"unknown", "whisper-small.en", ""} {
		_, over := w.connect("/v1/ai/direct", aKey, name)
		select {
		case err := <-over:
			if !errors.Is(err, direct.ErrRefused) {
				t.Errorf("%q: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%q is not refused", name)
		}
	}
}

// A customer's own program at home reaches the program of that customer directly, as long as the key is good.
func TestAProgramIsReachedDirectly(t *testing.T) {
	w := newWorld(t, newLedger(0))
	w.direct.every = 100 * time.Millisecond
	w.home()
	end, over := w.connect("/v1/programs/"+program+"/direct", aKey, "")
	w.isDirect(end)
	r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost/a?b=c", nil)
	answer, err := end.Nearest()[0].RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	said, _ := io.ReadAll(answer.Body)
	if _ = answer.Body.Close(); string(said) != "GET /a?b=c host=localhost\n" || w.asked.Load() != 0 {
		t.Errorf("%q, and %d requests over the line", said, w.asked.Load())
	}
	w.revoked.Store(true)
	select {
	case err := <-over:
		if !errors.Is(err, direct.ErrRefused) {
			t.Error(err)
		}
	case <-time.After(15 * time.Second):
		t.Error("the key was taken back, and the connection goes on")
	}
}

// What comes to our door goes directly as soon as there is a way, and over the line until then.
func TestTheDoorIsNear(t *testing.T) {
	w := newWorld(t, newLedger(0))
	w.home()
	// Here both are in one network, and there is no server that would tell them their address outside.
	w.direct.meet.From = func(*http.Request) netip.Addr { return w.From("") }
	ask := func(run string) error {
		r, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://ignored/a?b=c", strings.NewReader("hello"))
		r.Header.Set("Connection", "X-Of-The-Hop")
		r.Header.Set("X-Of-The-Hop", "1")
		answer, err := w.direct.Lines().Do(t.Context(), "a-computer", run, r)
		if err != nil {
			return err
		}
		defer func() { _ = answer.Body.Close() }()
		if run == gone { // over the line that is a status of the home
			return nil
		}
		if said, err := io.ReadAll(answer.Body); err != nil || string(said) != "POST /a?b=c host=localhost\nhello" {
			t.Fatalf("%q %v", said, err)
		}
		return nil
	}
	w.soon("it stays on the line", func() bool {
		before := w.asked.Load()
		if err := ask(strings.Repeat("1", 32)); err != nil {
			t.Fatal(err)
		}
		return w.asked.Load() == before
	})
	if w.asked.Load() == 0 {
		t.Error("the first request has waited")
	}
	// A run that is not there: that is what the door hears, and it is not asked again over the line.
	w.soon("a run that is gone was found", func() bool { return errors.Is(ask(gone), line.ErrNoRun) })
}

// A question that goes to a model directly is charged once in the ledger, when both ends have said what it was.
func TestAModelIsReachedDirectly(t *testing.T) {
	l := newLedger(150)
	w := newWorld(t, l)
	w.home()
	end, _ := w.connect("/v1/ai/direct", aKey, model)
	w.isDirect(end)
	l.is(t, "a connection is there", openUnits, 0)
	door := httptest.NewServer(http.NotFoundHandler()) // nothing goes there
	defer door.Close()
	to, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, door.URL, nil)
	local := httptest.NewServer(&direct.LocalAI{Door: to.URL, Key: aKey, Connect: func(string) (*direct.End, error) { return end, nil }})
	defer local.Close()
	for n := range 2 {
		answer, err := http.Post(local.URL+"/v1/chat/completions", "application/json", //nolint:noctx // our own address
			strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"hello"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		said, _ := io.ReadAll(answer.Body)
		if _ = answer.Body.Close(); answer.StatusCode != http.StatusOK || !strings.Contains(string(said), `"hello"`) {
			t.Fatalf("%d %s", answer.StatusCode, said)
		}
		// A short question and 2,100 tokens.
		w.soon("it is not charged", func() bool {
			l.mu.Lock()
			defer l.mu.Unlock()
			return len(l.used) >= n+1 && l.credit+l.heldLocked() == 150-7*(n+1)
		})
	}
}

// While nobody answers who knows the keys, one may have been taken back. A moment of that ends nothing, and no
// connection outlives it.
func TestAKeyThatNobodyCanCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &world{t: t}
		who, _ := w.Validate(t.Context(), aKey)
		d := &Direct{Options: Options{Customers: w}, every: keyEvery, sure: sureFor}
		allowed := d.still(aKey, who)
		is := func(when string, want error) {
			t.Helper()
			if err := allowed(t.Context()); !errors.Is(err, want) || errors.Is(err, meet.ErrUnsure) != (want == meet.ErrUnsure) || errors.Is(err, meet.ErrRefused) {
				t.Errorf("%s: %v", when, err)
			}
		}
		w.away.Store(true)
		time.Sleep(keyEvery - time.Second)
		is("before the next check", nil)
		time.Sleep(time.Second)
		is("the first check without an answer", errAway)
		time.Sleep(sureFor - time.Second)
		is("still within the time for that", errAway)
		w.away.Store(false)
		is("it answers again", nil)
		w.away.Store(true)
		time.Sleep(keyEvery + sureFor - time.Second)
		is("the time begins anew", errAway)
		time.Sleep(time.Second)
		is("too long without an answer", meet.ErrUnsure)
	})
	if keyEvery+sureFor > time.Minute {
		t.Error("a key that was taken back is good for more than a minute")
	}
}

// Then both ends are cut off, also from each other. Nobody comes in before there is an answer, and then without a word
// from anybody.
func TestADirectWayEndsWhenNobodyCanCheckTheKey(t *testing.T) {
	w := newWorld(t, newLedger(0))
	w.direct.every, w.direct.sure = 100*time.Millisecond, 100*time.Millisecond
	w.home()
	end, over := w.connect("/v1/programs/"+program+"/direct", aKey, "")
	w.isDirect(end)
	conn, err := end.Dial()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET /ticks HTTP/1.1\r\nHost: x\r\n\r\n")
	w.away.Store(true)
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.Copy(io.Discard, conn); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("what runs goes on: %v", err)
	}
	w.soon("the home is still there", func() bool { return len(end.Nearest()) == 0 })
	for range 20 {
		if len(end.Nearest()) > 0 {
			t.Fatal("somebody came in whom nobody has checked")
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-over:
		t.Fatalf("it was told that the key is wrong: %v", err)
	default:
	}
	w.away.Store(false)
	w.isDirect(end)
}
