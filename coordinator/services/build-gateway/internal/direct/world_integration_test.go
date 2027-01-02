//go:build integration

package direct

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const (
	workspace = "22222222-2222-4222-8222-222222222222"
	person    = "55555555-5555-4555-8555-555555555555"
	price     = credit.Amount(5_000_000) // of a unit

	pc1, pc2, pc3    = "aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002", "aaaaaaaa-0000-4000-8000-000000000003"
	run1, run2, run3 = "b0000000000000000000000000000001", "b0000000000000000000000000000002", "b0000000000000000000000000000003"
	mark1            = "c0000000000000000000000000000001"
)

// ledger is billing-svc: what it holds for a call is not free, the first end of a call counts, and one that nobody ends is
// given up after its time.
type ledger struct {
	mu     sync.Mutex
	has    credit.Amount
	free   bool                  // it is the customer's own computer
	refuse func(units int) error // what it says beside that
	asked  func()                // somebody asks to begin
	lost   error                 // the answer to a begin does not come back
	hears  func(call string) error
	late   func(call string) error // the answer to an end does not come back
	held   map[string]ai.Charge
	at     map[string]time.Time
	now    func() time.Time
	paid   map[string]int
	begun  []int // the units that were asked for
	ends   int
}

func (l *ledger) Account(context.Context, string) (credit.Account, error) {
	panic("the door asks for that")
}

func (l *ledger) Begin(_ context.Context, c ai.Charge) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.asked != nil {
		l.asked()
	}
	l.begun = append(l.begun, c.Units)
	if _, twice := l.held[c.Call]; twice || !jtiRe.MatchString(c.Call) {
		return false, errors.New("the call " + c.Call + " is there already or has no number")
	}
	if l.refuse != nil {
		if err := l.refuse(c.Units); err != nil {
			return false, err
		}
	}
	if l.free {
		return true, nil
	}
	available, held := l.stands()
	switch needs := price * credit.Amount(c.Units); {
	case available >= needs+price*credit.Amount(c.Leave):
	case available+held < needs:
		return false, &credit.Refusal{Code: credit.Insufficient, Needed: needs, Available: available}
	default:
		return false, &credit.Refusal{Code: credit.TryLater, Reason: "credit", Needed: needs, Available: available}
	}
	l.held[c.Call], l.at[c.Call] = c, l.now()
	return false, l.lost
}

// stands is what is free, and what is held for the calls that have not ended.
func (l *ledger) stands() (available, held credit.Amount) {
	available = l.has
	for call, c := range l.held {
		if units, over := l.paid[call]; over {
			available -= price * credit.Amount(units)
		} else {
			available, held = available-price*credit.Amount(c.Units), held+price*credit.Amount(c.Units)
		}
	}
	return available, held
}

func (l *ledger) End(ctx context.Context, call, ws string, units int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ends++
	if l.hears != nil {
		if err := l.hears(call); err != nil {
			return err
		}
	}
	c, ok := l.held[call]
	if !ok || c.Workspace != ws {
		return &credit.Refusal{Code: "unknown_call"}
	}
	if l.now().Sub(l.at[call]) > cmp.Or(c.Hold, 30*time.Minute) {
		units = 0
	}
	if _, twice := l.paid[call]; !twice {
		l.paid[call] = min(units, c.Units)
	}
	if l.late != nil {
		return l.late(call)
	}
	return nil
}

// world is everything around the passes.
type world struct {
	t        *testing.T
	pool     *pgxpool.Pool
	ledger   *ledger
	table    *Table
	passes   *Passes
	accounts *Accounts
	url      string

	who    auth.Identity
	places []ai.Place // what the door for AI allows, the best one first
	no     *ai.No
	here   []Here
	silent error // vpn-svc does not answer
	free   int   // computers that can pass on
	looked int   // so many times that was asked for

	later time.Duration // the clock is so much ahead
	log   bytes.Buffer
}

func (w *world) Caller(*http.Request) (auth.Identity, *ai.No) { return w.who, nil }

func (w *world) Places(context.Context, auth.Identity, string, func(context.Context, []string) (map[string]map[string]int, error)) ([]ai.Place, *ai.No) {
	return slices.Clone(w.places), w.no
}

func (w *world) Computers(_ context.Context, ids []string) ([]Here, error) {
	return slices.DeleteFunc(slices.Clone(w.here), func(h Here) bool { return !slices.Contains(ids, h.ID) }), w.silent
}

func (w *world) Carriers(context.Context) (int, error) {
	w.looked++
	return w.free, w.silent
}

var (
	identities = map[string]*ecdsa.PrivateKey{pc1: newIdentity(), pc2: newIdentity(), pc3: newIdentity()}
	ourKey     = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
)

func newIdentity() *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return key
}

func text32(key []byte) string { return base64.RawURLEncoding.EncodeToString(key) }

type signer struct{ broken error }

func (s *signer) Sign(p shared.Pass) (string, error) {
	if s.broken != nil {
		return "", s.broken
	}
	return shared.Sign(p, shared.KeyID(ourKey.Public().(ed25519.PublicKey)), ourKey)
}

func (s *signer) Public() shared.Keys {
	public := ourKey.Public().(ed25519.PublicKey)
	return shared.Keys{shared.KeyID(public): public}
}

// newWorld has three computers with a copy each, which all can be reached. Run:
// BUILD_GATEWAY_TEST_DATABASE_URL=postgres://… go test -tags integration ./internal/direct
func newWorld(t *testing.T) *world {
	t.Helper()
	url := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := &world{t: t, pool: pool, who: auth.Identity{WorkspaceID: workspace, UserID: person, KeyName: "ci"},
		ledger: &ledger{has: 1e6 * price, held: map[string]ai.Charge{}, at: map[string]time.Time{}, paid: map[string]int{}}}
	w.table = NewTable(pool)
	w.table.now = func() time.Time { return time.Now().Add(w.later) }
	w.ledger.now = w.table.now
	if err := errors.Join(w.table.EnsureSchema(t.Context()), store.NewPostgres(pool, time.Now).EnsureSchema(t.Context())); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `TRUNCATE build_gateway_direct_passes, build_gateway_closed_workspaces`); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"1", "2", "3"} {
		w.places = append(w.places, ai.Place{Run: run1[:31] + n, Provider: pc1[:35] + n, Owner: "owner-" + n, For: mark1[:31] + n})
		w.here = append(w.here, Here{ID: pc1[:35] + n, Key: text32(bytes.Repeat([]byte(n), 32)), Customers: true})
	}
	log := slog.New(slog.NewTextHandler(&w.log, nil))
	w.accounts = NewAccounts(w.table, w.ledger, func(_ context.Context, id string) ([]byte, error) {
		key, ok := identities[id]
		if !ok {
			return nil, providerauth.ErrInvalid
		}
		return x509.MarshalPKIXPublicKey(&key.PublicKey)
	}, log)
	w.passes = &Passes{Table: w.table, Door: w, Ledger: w.ledger, Ways: w, Signer: &signer{}, Way: "wss://api.example/v1/vpn/way", STUN: []string{"a:1", "b:2"}, Through: true, Log: log}
	r := chi.NewRouter()
	w.passes.Mount(r)
	w.accounts.Mount(r)
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	w.url = s.URL
	return w
}

// door is the program of a customer.
type door struct {
	key, signs ed25519.PrivateKey
}

func newDoor() *door {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	_, signs, _ := ed25519.GenerateKey(rand.Reader)
	return &door{key, signs}
}

func (d *door) asks(more map[string]any) map[string]any {
	q := map[string]any{"kind": "ai", "model": "gpt-oss-20b", "key": text32(d.key.Public().(ed25519.PublicKey)), "signs": text32(d.signs.Public().(ed25519.PublicKey)), "reach": "usual"}
	for name, value := range more {
		q[name] = value
	}
	return q
}

// said is the answer to a door.
type said struct {
	status int
	header http.Header
	pass
	Error struct{ Code, Message string } `json:"error"`
	Over  bool                           `json:"through"`
}

// read is what the computer reads in the pass.
func (s said) read(w *world) shared.Pass {
	w.t.Helper()
	p, err := (&signer{}).Public().Check(s.Pass, w.table.now())
	if err != nil {
		w.t.Fatalf("the pass is not good: %v (%+v)", err, s)
	}
	at := slices.IndexFunc(w.places, func(at ai.Place) bool { return at.Run == p.Run })
	if at < 0 || p.ToID != shared.ComputerMark(p.JTI, w.places[at].Provider) {
		w.t.Errorf("the pass does not name the computer of its run: %+v", p)
	}
	return p
}

func (w *world) post(path, bearer, version string, body any) (int, http.Header, []byte) {
	w.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(w.t.Context(), http.MethodPost, w.url+path, bytes.NewReader(raw))
	if err != nil {
		w.t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if version != "" {
		req.Header.Set("Iogrid-Door", version)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got bytes.Buffer
	if _, err := got.ReadFrom(resp.Body); err != nil {
		w.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, got.Bytes()
}

func (w *world) ask(d *door, more map[string]any) (s said) {
	w.t.Helper()
	status, header, body := w.post("/v1/direct/passes", "", "1.0", d.asks(more))
	if err := json.Unmarshal(body, &s); err != nil {
		w.t.Fatalf("%d %s: %v", status, body, err)
	}
	s.status, s.header = status, header
	return s
}

// gets is an ask that has to end with a pass.
func (w *world) gets(d *door, more map[string]any) (said, shared.Pass) {
	w.t.Helper()
	s := w.ask(d, more)
	if s.status != http.StatusCreated {
		w.t.Fatalf("no pass: %d %+v\n%s", s.status, s.Error, w.log.String())
	}
	return s, s.read(w)
}

// goes is gets for a new door that has to come to this copy.
func (w *world) goes(want string) {
	w.t.Helper()
	if _, p := w.gets(newDoor(), nil); p.Run != want {
		w.t.Errorf("it goes to %s, want %s", p.Run, want)
	}
}

func (w *world) refuses(s said, status int, code string) {
	w.t.Helper()
	if s.status != status || s.Error.Code != code || s.Error.Message == "" || s.Pass != "" {
		w.t.Errorf("%d %+v, want %d %s", s.status, s.Error, status, code)
	}
	if wait := status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests; wait != (s.header.Get("Retry-After") != "") {
		w.t.Errorf("%d with Retry-After %q", status, s.header.Get("Retry-After"))
	}
}

// leftWith is how many units are free in the ledger, and how many are held.
func (w *world) leftWith(free, held int) {
	w.t.Helper()
	w.ledger.mu.Lock()
	defer w.ledger.mu.Unlock()
	if a, h := w.ledger.stands(); a != price*credit.Amount(free) || h != price*credit.Amount(held) {
		w.t.Errorf("%d units are free and %d are held, want %d and %d", a/price, h/price, free, held)
	}
}

// hands is a computer that hands in receipts.
func (w *world) hands(provider string, receipts ...any) int {
	w.t.Helper()
	token, err := providerauth.Token(provider, identities[provider])
	if err != nil {
		w.t.Fatal(err)
	}
	status, _, _ := w.post("/v1/direct/receipts", token, "", map[string]any{"receipts": receipts})
	return status
}

func (w *world) kept(receipts ...any) {
	w.t.Helper()
	if status := w.hands(pc1, receipts...); status != http.StatusNoContent {
		w.t.Fatalf("the receipts: %d", status)
	}
}

func (w *world) round() {
	w.t.Helper()
	if err := w.accounts.Round(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

// costs is what the ledger took for a pass; -1: it waits.
func (w *world) costs(jti string, want int) {
	w.t.Helper()
	w.ledger.mu.Lock()
	defer w.ledger.mu.Unlock()
	got, ok := w.ledger.paid[jti]
	if !ok {
		got = -1
	}
	if got != want {
		w.t.Errorf("the pass costs %d, want %d\n%s", got, want, w.log.String())
	}
}

type aRow struct {
	Signed, Counted int64
	Ended, Closed   bool
}

func (w *world) row(jti string) (r aRow) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT signed, counted, ended_at IS NOT NULL, closed_at IS NOT NULL FROM build_gateway_direct_passes WHERE jti = $1`, jti).
		Scan(&r.Signed, &r.Counted, &r.Ended, &r.Closed); err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) rows() (n int) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM build_gateway_direct_passes`).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}
