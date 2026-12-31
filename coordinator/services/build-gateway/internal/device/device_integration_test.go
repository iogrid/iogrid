//go:build integration

package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/limit"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	home   = "7a1d6c9e-0000-4000-8000-000000000001"
	person = "7a1d6c9e-0000-4000-8000-0000000000aa"
)

// keyMaker makes keys that say what they are for, or fails.
type keyMaker struct {
	made atomic.Int32
	err  error
}

func (k *keyMaker) Mint(_ context.Context, workspace, user, name, scope string) (string, error) {
	if k.err != nil {
		return "", k.err
	}
	return fmt.Sprintf("iog_%d %s %s %s %s", k.made.Add(1), workspace, user, name, scope), nil
}

type world struct {
	*testing.T
	s    *Service
	keys *keyMaker
	pool *pgxpool.Pool
	at   time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tables := NewTables(pool)
	for range 2 {
		if err := tables.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `TRUNCATE build_gateway_asks`); err != nil {
		t.Fatal(err)
	}
	w := &world{T: t, keys: &keyMaker{}, pool: pool, at: time.Now().Truncate(time.Second)}
	w.s = New(tables, w.keys, &Programs{May: func(workspace string) bool { return workspace == home }, GridADay: "70"}, slog.New(slog.DiscardHandler))
	w.s.now = func() time.Time { return w.at }
	return w
}

func (w *world) asks() Asked {
	w.Helper()
	a, err := w.s.Ask(w.Context(), "agenity", "Agenity", "ai")
	if err != nil {
		w.Fatal(err)
	}
	return a
}

func (w *world) says(code string, yes bool) {
	w.Helper()
	if err := w.s.Say(w.Context(), code, Answer{Yes: yes, WorkspaceID: home, UserID: person}); err != nil {
		w.Fatal(err)
	}
}

// comes is the program that comes for its key.
func (w *world) comes(a Asked, want error) string {
	w.Helper()
	key, err := w.s.Token(w.Context(), "agenity", a.Device)
	if !errors.Is(err, want) || (err == nil) != (key != "") {
		w.Fatalf("the program hears %q, %v; want %v", key, err, want)
	}
	return key
}

func (w *world) later(d time.Duration) { w.at = w.at.Add(d) }

func (w *world) rows(where string, args ...any) (n int) {
	w.Helper()
	if err := w.pool.QueryRow(w.Context(), `SELECT count(*) FROM build_gateway_asks x WHERE `+where, args...).Scan(&n); err != nil {
		w.Fatal(err)
	}
	return n
}

func TestAProgramGetsOneKeyForOneYes(t *testing.T) {
	w := newWorld(t)
	a := w.asks()
	w.comes(a, ErrPending)
	w.later(2 * time.Second)
	w.comes(a, ErrHurry) // and from now on 10 seconds
	w.later(6 * time.Second)
	w.comes(a, ErrHurry) // 15
	w.later(14 * time.Second)
	w.comes(a, ErrPending)

	ask, err := w.s.Look(w.Context(), strings.ToLower(a.Code))
	if err != nil || ask.Name != "Agenity" || ask.Scope != "ai" || ask.Code != a.Code || ask.Until.Sub(w.at) != lasts-22*time.Second {
		t.Fatalf("the person sees %+v, %v", ask, err)
	}
	w.says(a.Code, true)
	if err := w.s.Say(t.Context(), a.Code, Answer{}); !errors.Is(err, ErrCode) {
		t.Fatalf("a second answer: %v", err)
	}
	if _, err := w.s.Look(t.Context(), a.Code); !errors.Is(err, ErrCode) {
		t.Fatalf("an answered question is shown again: %v", err)
	}
	if _, err := w.s.Token(t.Context(), "another", a.Device); !errors.Is(err, ErrGrant) {
		t.Fatalf("another program with this code: %v", err)
	}
	w.later(15 * time.Second)
	key := w.comes(a, nil)
	if want := "iog_1 " + home + " " + person + " Agenity ai"; key != want {
		t.Fatalf("the key %q, want %q", key, want)
	}
	w.later(time.Minute)
	w.comes(a, ErrGrant)
	if n := w.keys.made.Load(); n != 1 {
		t.Fatalf("%d keys were made", n)
	}
	// Neither the key nor the program's own code is in the table, in whatever form it writes bytes.
	if n := w.rows(`strpos(x::text, $1) + strpos(x::text, 'iog_') + strpos(encode(x.code_hash, 'escape'), $1) > 0`, a.Device); n != 0 {
		t.Fatal("the table has the code or the key")
	}
}

func TestManyAtOnceGetOneKey(t *testing.T) {
	w := newWorld(t)
	a := w.asks()
	w.says(a.Code, true)
	var got atomic.Int32
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			if key, err := w.s.Token(t.Context(), "agenity", a.Device); err == nil && key != "" {
				got.Add(1)
			}
		})
	}
	all.Wait()
	if got.Load() != 1 || w.keys.made.Load() != 1 {
		t.Fatalf("%d got a key, %d were made", got.Load(), w.keys.made.Load())
	}
}

func TestANoAndSilence(t *testing.T) {
	w := newWorld(t)
	no, silent, slow := w.asks(), w.asks(), w.asks()
	w.says(no.Code, false)
	if n := w.rows(`workspace_id <> '' OR user_id <> ''`); n != 0 {
		t.Fatal("a no has written down who said it")
	}
	w.comes(no, ErrNo)
	w.says(slow.Code, true)
	w.later(lasts)
	w.comes(silent, ErrLate)
	w.comes(slow, ErrLate) // a yes is no longer good than the question
	if err := w.s.Say(t.Context(), silent.Code, Answer{Yes: true, WorkspaceID: home, UserID: person}); !errors.Is(err, ErrCode) {
		t.Fatalf("a yes that comes late: %v", err)
	}
	w.later(kept - time.Second)
	young := w.asks()
	for _, left := range []int{4, 4, 1} {
		if err := w.s.tables.Sweep(t.Context(), w.at); err != nil {
			t.Fatal(err)
		}
		if n := w.rows(`true`); n != left {
			t.Fatalf("%d questions are kept, want %d", n, left)
		}
		w.later(time.Second)
	}
	w.comes(young, ErrPending)
	w.comes(silent, ErrGrant)
	if n := w.keys.made.Load(); n != 0 {
		t.Fatalf("%d keys were made", n)
	}
}

func TestAKeyThatCannotBeMadeIsMadeLater(t *testing.T) {
	w := newWorld(t)
	a, away := w.asks(), errors.New("billing-svc is away")
	w.says(a.Code, true)
	w.keys.err = away
	w.comes(a, away)
	w.keys.err = nil
	w.later(pause)
	w.comes(a, nil)
	w.later(pause)
	w.comes(a, ErrGrant)
}

// billing-svc may have made the key, and its answer is lost. A second try would leave a second one.
func TestOneYesIsForOneKeyAlsoWhenItIsLost(t *testing.T) {
	w := newWorld(t)
	a := w.asks()
	w.says(a.Code, true)
	w.keys.err = fmt.Errorf("no answer: %w", ErrMaybe)
	w.comes(a, ErrLate)
	w.keys.err = nil
	w.later(pause)
	w.comes(a, ErrLate) // also when it had hung up the first time
}

func TestWhoMayGiveNoKeyAwayAnyMoreGivesNone(t *testing.T) {
	w := newWorld(t)
	a := w.asks()
	w.says(a.Code, true)
	w.keys.err = fmt.Errorf("they left the team a second ago: %w", ErrNo)
	w.comes(a, ErrNo)
	w.keys.err = nil
	w.later(pause)
	w.comes(a, ErrNo)
}

func TestWhatIsNoQuestion(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		client, name, scope string
		want                error
	}{
		{"agenity", "Agenity", "", ErrScope},
		{"agenity", "Agenity", "ai programs", ErrScope},
		{"agenity", "Agenity", "builds", ErrScope},
		{"agenity", "", "ai", ErrRequest},
		{"agenity", "<b>ioGrid</b>", "ai", ErrRequest},
		{"", "Agenity", "ai", ErrRequest},
	} {
		if _, err := w.s.Ask(t.Context(), c.client, c.name, c.scope); !errors.Is(err, c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if err := w.s.Say(t.Context(), w.asks().Code, Answer{Yes: true, WorkspaceID: home}); err == nil {
		t.Error("a yes of nobody is taken")
	}
	// So many wait at once, and no more. When their time is over, there is room again.
	if _, err := w.pool.Exec(t.Context(), `
INSERT INTO build_gateway_asks (code_hash, user_code, client, name, scope, state, ends_at, pause_s)
SELECT int4send(n), n::text, 'x', 'x', 'ai', 'waiting', $1, 5 FROM generate_series(1, $2::int) n`, w.at.Add(time.Minute), mostOpen); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Ask(t.Context(), "agenity", "Agenity", "ai"); !errors.Is(err, ErrFull) {
		t.Fatalf("one too many: %v", err)
	}
	w.later(time.Minute)
	w.asks()
}

// Nobody gets a key that opens nothing: not while programs are off, and not for a workspace that may order none.
func TestAKeyForProgramsOnlyWhereTheyAreTaken(t *testing.T) {
	const other = "7a1d6c9e-0000-4000-8000-000000000002"
	w := newWorld(t)
	asks := func() Asked {
		t.Helper()
		a, err := w.s.Ask(t.Context(), "agenity", "Agenity", "programs")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	sees := func(a Asked, gridADay string) {
		t.Helper()
		if ask, err := w.s.Look(t.Context(), a.Code); err != nil || ask.GridADay != gridADay {
			t.Errorf("the person sees %+v, %v; want %q a day", ask, err, gridADay)
		}
	}
	a, early := asks(), asks()
	sees(a, "70")
	sees(w.asks(), "") // for the AI
	if err := w.s.Say(t.Context(), a.Code, Answer{Yes: true, WorkspaceID: other, UserID: person}); !errors.Is(err, ErrOff) {
		t.Fatalf("a yes for a workspace that may order nothing: %v", err)
	}
	w.comes(a, ErrPending) // the person may take another one
	w.says(a.Code, true)
	w.later(pause)
	w.comes(a, nil)

	w.s.programs = nil
	if _, err := w.s.Ask(t.Context(), "agenity", "Agenity", "programs"); !errors.Is(err, ErrScope) {
		t.Errorf("a question while programs are off: %v", err)
	}
	sees(early, "")
	if err := w.s.Say(t.Context(), early.Code, Answer{Yes: true, WorkspaceID: home, UserID: person}); !errors.Is(err, ErrOff) {
		t.Errorf("a yes while programs are off: %v", err)
	}
	w.says(early.Code, false)
	w.comes(early, ErrNo)
	w.says(w.asks().Code, true) // the AI has nothing to do with it
}

func TestWhoGoesTakesTheAnswersAlong(t *testing.T) {
	w := newWorld(t)
	for _, end := range []func() error{
		func() error { return w.s.tables.EndWorkspace(t.Context(), strings.ToUpper(home)) },
		func() error { return w.s.tables.EndPerson(t.Context(), strings.ToUpper(person)) },
	} {
		a, open := w.asks(), w.asks()
		w.says(a.Code, true)
		if err := errors.Join(end(), end(), w.s.tables.EndPerson(t.Context(), "")); err != nil {
			t.Fatal(err)
		}
		w.comes(a, ErrGrant)
		w.comes(open, ErrPending) // nobody has answered it, so it belongs to nobody
	}
}

// The shapes that a program relies on, letter for letter (docs/contracts/device-v1.md).
func TestTheRoutes(t *testing.T) {
	w := newWorld(t)
	r := chi.NewRouter()
	(&HTTP{Service: w.s, Page: "https://iogrid.example/connect/app", ServiceToken: "ours"}).Mount(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	call := func(path, kind, body string, headers ...string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", kind)
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		var said map[string]any
		if len(raw) > 0 && json.Unmarshal(raw, &said) != nil {
			t.Fatalf("%s answers %q", path, raw)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s may be kept", path)
		}
		return resp.StatusCode, said
	}
	const doc, form = "application/json", "application/x-www-form-urlencoded"
	refuses := func(path, kind, body string, want string) {
		t.Helper()
		if code, said := call(path, kind, body); code != 400 || said["error"] != want {
			t.Errorf("%s %s: %d %v, want 400 %s", path, body, code, said, want)
		}
	}
	token := func(device string) string {
		return `{"grant_type":"` + grantType + `","device_code":"` + device + `","client_id":"agenity","client_name":"Agenity"}`
	}
	// How a program finds out whether this way is there: any no but a 404.
	refuses("/v1/device/token", doc, token("none"), "invalid_grant")
	refuses("/v1/device/token", doc, `{"grant_type":"password"}`, "unsupported_grant_type")
	refuses("/v1/device/token", doc, token(""), "invalid_request")
	refuses("/v1/device/token", doc, `[]`, "invalid_request")
	refuses("/v1/device/code", doc, `{"client_id":"agenity","client_name":"Agenity","scope":"all"}`, "invalid_scope")
	refuses("/v1/device/code", doc, `{"client_id":"agenity","client_name":"Agenity","scope":"ai programs"}`, "invalid_scope") // one key is for one thing
	programs := w.s.programs
	for _, c := range []struct {
		on   *Programs
		says string
	}{{nil, "scope must be one of these: ai. A key is for one thing."}, {programs, "scope must be one of these: ai, programs. A key is for one thing."}} {
		w.s.programs = c.on
		if _, said := call("/v1/device/code", doc, `{"client_id":"agenity","client_name":"Agenity","scope":"all"}`); said["error_description"] != c.says {
			t.Errorf("a wrong scope hears %q", said["error_description"])
		}
	}
	refuses("/v1/device/code", doc, `{"client_id":"agenity","client_name":7,"scope":"ai"}`, "invalid_request")

	for _, c := range []struct{ kind, body, scope string }{
		{doc, `{"client_id":"agenity","client_name":"Agenity","scope":"ai","more":[1]}`, "ai"},
		{form, url.Values{"client_id": {"agenity"}, "client_name": {"Agenity"}, "scope": {"programs"}}.Encode(), "programs"},
	} {
		code, asked := call("/v1/device/code", c.kind, c.body)
		mine, _ := asked["device_code"].(string)
		seen, _ := asked["user_code"].(string)
		if code != 200 || mine == "" || len(seen) != 9 || asked["verification_uri"] != "https://iogrid.example/connect/app" ||
			asked["verification_uri_complete"] != "https://iogrid.example/connect/app?code="+seen || asked["expires_in"] != 600.0 || asked["interval"] != 5.0 {
			t.Fatalf("a question: %d %v", code, asked)
		}
		refuses("/v1/device/token", doc, token(mine), "authorization_pending")
		refuses("/v1/device/token", doc, token(mine), "slow_down")

		// Without the token of our own services, or from outside, nobody looks and nobody answers.
		look, yes := `{"code":"`+seen+`"}`, `{"code":"`+seen+`","yes":true,"workspace_id":"`+home+`","user_id":"`+person+`"}`
		for _, path := range []string{"/internal/v1/device/look", "/internal/v1/device/answer"} {
			for _, with := range [][]string{nil, {"Authorization", "Bearer theirs"}, {"Authorization", "Bearer ours", svcauth.OutsideHeader, "1"}} {
				if code, said := call(path, doc, yes, with...); code != 401 {
					t.Fatalf("%s with %v: %d %v", path, with, code, said)
				}
			}
		}
		ours := []string{"Authorization", "Bearer ours"}
		if code, said := call("/internal/v1/device/look", doc, look, ours...); code != 200 || said["name"] != "Agenity" || said["scope"] != c.scope || said["code"] != seen || said["until"] == nil {
			t.Fatalf("look: %d %v", code, said)
		}
		if code, said := call("/internal/v1/device/answer", doc, `{"code":"`+seen+`","yes":true}`, ours...); code != 400 {
			t.Fatalf("a yes of nobody: %d %v", code, said)
		}
		if c.scope == "programs" {
			if code, said := call("/internal/v1/device/answer", doc, strings.Replace(yes, home, person, 1), ours...); code != 409 || said["code"] != "programs_off" {
				t.Fatalf("yes for a workspace without programs: %d %v", code, said)
			}
		}
		if code, said := call("/internal/v1/device/answer", doc, yes, ours...); code != 204 {
			t.Fatalf("yes: %d %v", code, said)
		}
		for path, body := range map[string]string{"look": look, "answer": yes} {
			if code, said := call("/internal/v1/device/"+path, doc, body, ours...); code != 404 || said["code"] != "code_unknown" {
				t.Fatalf("%s after the answer: %d %v", path, code, said)
			}
		}
		w.later(time.Minute)
		code, got := call("/v1/device/token", form, url.Values{"grant_type": {grantType}, "device_code": {mine}, "client_id": {"agenity"}}.Encode())
		key, _ := got["access_token"].(string)
		if code != 200 || !strings.HasSuffix(key, home+" "+person+" Agenity "+c.scope) || got["token_type"] != "Bearer" || len(got) != 2 {
			t.Fatalf("the key: %d %v", code, got)
		}
		refuses("/v1/device/token", doc, token(mine), "invalid_grant")
	}

	// A fault of ours says nothing about us.
	w.keys.err = errors.New("dial billing-svc.internal: refused")
	a := w.asks()
	w.says(a.Code, true)
	if code, said := call("/v1/device/token", doc, token(a.Device)); code < 500 || strings.Contains(fmt.Sprint(said), "billing") || said["error"] == "" {
		t.Fatalf("a fault: %d %v", code, said)
	}

	// One caller begins so many in ten minutes. The test comes from an address that is nobody's: the larger limit.
	for range limit.OfUnknown {
		code, _ := call("/v1/device/code", doc, `{"client_id":"agenity","client_name":"Agenity","scope":"ai"}`)
		if code == http.StatusTooManyRequests {
			return
		}
	}
	t.Error("nobody is ever refused")
}
