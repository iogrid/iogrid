//go:build integration

package direct

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
)

func TestAPass(t *testing.T) {
	w, me := newWorld(t), newDoor()
	q := me.asks(nil)
	s, p := w.gets(me, nil)
	c, ok := w.ledger.held[p.JTI]
	if !ok || c.Workspace != workspace || c.Key != "ci" || c.OrderedBy != person || c.Run != run1 || c.Provider != pc1 || c.Owner != "owner-1" || c.Units != 1000 {
		t.Errorf("the ledger holds %+v", c)
	}
	if text32(p.From[:]) != q["key"] || text32(p.Signs[:]) != q["signs"] || text32(p.To[:]) != w.here[0].Key || p.Kind != "ai" || p.Run != run1 ||
		p.For != mark1 || p.Most != 1000 || p.Own || p.Expires.Sub(p.Issued) != 10*time.Minute {
		t.Errorf("%+v", p)
	}
	if s.Computer != w.here[0].Key || s.Way != "wss://api.example/v1/vpn/way" || s.Run != p.Run || !s.Expires.Equal(p.Expires) || s.Most != p.Most {
		t.Errorf("%+v", s)
	}
	raw, _ := json.Marshal(s)
	for _, hidden := range []string{pc1, "owner-1"} {
		if strings.Contains(string(raw)+w.log.String(), hidden) {
			t.Errorf("the answer or the log names %s", hidden)
		}
	}
	if s.header.Get("Cache-Control") != "no-store" {
		t.Error("something in between may keep the pass")
	}
}

func TestTheStartAndTheKeys(t *testing.T) {
	w := newWorld(t)
	get := func(path string, into any) http.Header {
		resp, err := http.Get(w.url + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%d, %v", resp.StatusCode, err)
		}
		return resp.Header
	}
	var start struct {
		STUN   []string `json:"stun"`
		Oldest string   `json:"oldest_door"`
	}
	if get("/v1/direct/start", &start); !slices.Equal(start.STUN, []string{"a:1", "b:2"}) || start.Oldest != "1.0" {
		t.Errorf("%+v", start)
	}
	var keys shared.Keys
	header := get("/v1/direct/keys", &keys)
	s, _ := w.gets(newDoor(), nil)
	if _, err := keys.Check(s.Pass, time.Now()); err != nil || header.Get("Cache-Control") != "max-age=600" {
		t.Errorf("%v, %v", err, header)
	}
}

func TestAWrongQuestion(t *testing.T) {
	w, me := newWorld(t), newDoor()
	for name, more := range map[string]map[string]any{
		"another kind": {"kind": "build"}, "no kind": {"kind": ""}, "no key": {"key": ""}, "a short key": {"key": "AAAA"}, "a key with padding": {"signs": text32(make([]byte, 32)) + "="},
		"another word for the network": {"reach": "good"}, "a pass that is none": {"not": []string{"x"}}, "too many passes": {"not": slices.Repeat([]string{strings.Repeat("a", 32)}, 9)},
		"no text": {"model": 7}, "too long": {"model": strings.Repeat("a", 5000)},
	} {
		t.Log(name)
		w.refuses(w.ask(me, more), http.StatusBadRequest, "bad_request")
	}
	for version, code := range map[string]string{"": "bad_request", "x": "bad_request", "1": "bad_request", "-1.0": "bad_request", "0.9": "door_too_old", "0.10.2": "door_too_old"} {
		status, header, body := w.post("/v1/direct/passes", "", version, me.asks(nil))
		s := said{status: status, header: header}
		if err := json.Unmarshal(body, &s); err != nil {
			t.Fatal(err)
		}
		w.refuses(s, http.StatusBadRequest, code)
	}
	if len(w.ledger.begun) != 0 || w.rows() != 0 {
		t.Error("the ledger was asked")
	}
}

// What the door for AI says to a customer goes to him as it is, and nothing is held.
func TestTheDoorSaysNo(t *testing.T) {
	w := newWorld(t)
	w.no = ai.Refused(http.StatusServiceUnavailable, "model_not_ready", "Nobody is there.", time.Second)
	s := w.ask(newDoor(), nil)
	w.refuses(s, http.StatusServiceUnavailable, "model_not_ready")
	if s.Over || len(w.ledger.begun) != 0 || w.rows() != 0 {
		t.Errorf("%+v", s)
	}
}

// Four doors of one key, each to its computer, and no fifth one, also when they all come at once. A new pass of the same
// door for the same computer is no other door.
func TestTheLimitOfDoors(t *testing.T) {
	w := newWorld(t)
	var got, no int
	var mu sync.Mutex
	var all sync.WaitGroup
	doors := make([]*door, 12)
	passes := make([]shared.Pass, 12)
	for i := range doors {
		doors[i] = newDoor()
		all.Go(func() {
			s := w.ask(doors[i], nil)
			mu.Lock()
			defer mu.Unlock()
			if s.status == http.StatusCreated {
				got, passes[i] = got+1, s.read(w)
				return
			}
			no++
			w.refuses(s, http.StatusTooManyRequests, "too_many_passes")
		})
	}
	all.Wait()
	if got != perKey || no != len(doors)-perKey {
		t.Fatalf("%d passes and %d refusals", got, no)
	}
	back := 0
	for _, units := range w.ledger.paid {
		if units != 0 {
			t.Errorf("a refusal costs %d", units)
		}
		back++
	}
	if back != no {
		t.Errorf("of %d refusals %d gave back what was held", no, back)
	}
	mine := slices.IndexFunc(passes, func(p shared.Pass) bool { return p.JTI != "" })
	w.gets(doors[mine], nil)
	w.who.KeyName = "another"
	w.gets(newDoor(), nil)
	w.who.KeyName = "ci"
	w.refuses(w.ask(newDoor(), nil), http.StatusTooManyRequests, "too_many_passes")
	w.later += shared.Longest
	w.gets(newDoor(), nil)
}

// One question beside another finds no room that the other one is just taking. Many keys, because it is a matter of luck.
func TestTheLimitAtTheSameTime(t *testing.T) {
	w := newWorld(t)
	for key := range 30 {
		var all sync.WaitGroup
		for i := range 8 {
			all.Go(func() {
				err := w.table.insert(t.Context(), given{
					jti: newJTI(), workspace: workspace, key: fmt.Sprint(key), run: run1, provider: pc1, kind: shared.AI, most: 9,
					signs: [32]byte{byte(i)}, issued: w.table.now(), expires: w.table.now().Add(shared.Longest),
				})
				if err != nil && !errors.Is(err, errTooMany) {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if got := w.rows(); got != (key+1)*perKey {
			t.Fatalf("%d passes of %d keys", got, key+1)
		}
	}
}

// A pass whose computer says that it is over makes room, and a loop ends.
func TestManyPassesOfOneDoor(t *testing.T) {
	w, me := newWorld(t), newDoor()
	for range passesPerKey {
		w.gets(me, nil)
	}
	w.refuses(w.ask(me, nil), http.StatusTooManyRequests, "too_many_passes")
	w.who.KeyName = "another"
	for range perKey {
		me := newDoor()
		_, p := w.gets(me, nil)
		w.kept(entry{"jti": p.JTI, "ended": true})
	}
	w.gets(newDoor(), nil)
}

func TestWhichComputer(t *testing.T) {
	goes := func(w *world, d *door, more map[string]any, want string) shared.Pass {
		t.Helper()
		_, p := w.gets(d, more)
		if p.Run != want || text32(p.To[:]) != w.here[slices.IndexFunc(w.places, func(at ai.Place) bool { return at.Run == want })].Key {
			t.Errorf("it goes to %s, want %s", p.Run, want)
		}
		return p
	}
	t.Run("the one that it is at", func(t *testing.T) {
		w, me := newWorld(t), newDoor()
		first := goes(w, me, nil, run1)
		slices.Reverse(w.places)
		slices.Reverse(w.here)
		goes(w, me, nil, run1) // a renewal stays, also when another one is better now
		goes(w, newDoor(), nil, run3)
		second := goes(w, me, map[string]any{"not": []string{first.JTI}}, run3)
		// A door with two tunnels renews each of them, when it names the passes of the other one.
		goes(w, me, map[string]any{"not": []string{second.JTI}}, run1)
		w.later += shared.Longest
		goes(w, me, nil, run3) // nothing stands any more
	})
	t.Run("the one that ends first", func(t *testing.T) {
		w, me := newWorld(t), newDoor()
		first := goes(w, me, nil, run1)
		w.later += time.Minute
		goes(w, me, map[string]any{"not": []string{first.JTI}}, run2)
		w.later += time.Minute
		goes(w, me, nil, run1)
		goes(w, me, nil, run2)
	})
	t.Run("not one that did not answer", func(t *testing.T) {
		w, me := newWorld(t), newDoor()
		a := goes(w, me, nil, run1)
		b := goes(w, me, map[string]any{"not": []string{a.JTI}}, run2)
		c := goes(w, me, map[string]any{"not": []string{a.JTI, b.JTI}}, run3)
		s := w.ask(me, map[string]any{"not": []string{a.JTI, b.JTI, c.JTI}})
		w.refuses(s, http.StatusServiceUnavailable, "no_direct_way")
		// A pass of another customer leaves no computer out.
		w.who.WorkspaceID = "33333333-3333-4333-8333-333333333333"
		goes(w, newDoor(), map[string]any{"not": []string{a.JTI}}, run1)
	})
	t.Run("not one whose owner has not agreed", func(t *testing.T) {
		w := newWorld(t)
		w.here[0].Customers = false
		goes(w, newDoor(), nil, run2)
		w.here[1].Key = "no key"
		goes(w, newDoor(), nil, run3)
		w.here[2].Customers = false
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "no_direct_way")
	})
	t.Run("directly before passed on", func(t *testing.T) {
		w := newWorld(t)
		w.free = 1
		w.here[0].Reach, w.here[1].Reach = "hard", "none"
		goes(w, newDoor(), map[string]any{"reach": "hard"}, run3)
		w.here[2].Reach = "hard"
		goes(w, newDoor(), map[string]any{"reach": "hard"}, run1)
		w.free = 0
		w.refuses(w.ask(newDoor(), map[string]any{"reach": "hard"}), http.StatusServiceUnavailable, "no_direct_way")
		looked := w.looked
		goes(w, newDoor(), nil, run1)
		if w.looked != looked {
			t.Error("it asks for somebody who passes on, and needs nobody")
		}
	})
	t.Run("no way", func(t *testing.T) {
		w := newWorld(t)
		s := w.ask(newDoor(), map[string]any{"reach": "none"})
		if w.refuses(s, http.StatusServiceUnavailable, "no_direct_way"); !s.Over {
			t.Error("the door is not told that the way over our server is there")
		}
		w.passes.Through = false
		s = w.ask(newDoor(), map[string]any{"reach": "none"})
		if w.refuses(s, http.StatusServiceUnavailable, "no_direct_way"); s.Over {
			t.Error("the door is told that the way over our server is there")
		}
		w.silent = errors.New("vpn-svc is away")
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "no_direct_way")
		w.silent, w.here = nil, nil
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "no_direct_way")
		if len(w.ledger.begun) != 0 || w.rows() != 0 {
			t.Error("something is held for a pass that nobody has")
		}
	})
}

// Who has less gets a smaller pass, down to 20 units.
func TestThePassIsAsLargeAsTheCredit(t *testing.T) {
	for name, c := range map[string]struct {
		has    credit.Amount
		refuse func(units int) error
		most   int // 0: none
		status int
		code   string
		begun  []int
	}{
		"enough":     {has: 1000 * price, most: 1000, begun: []int{1000}},
		"some":       {has: 437*price + 1, most: 437, begun: []int{1000, 437}},
		"just 20":    {has: 20 * price, most: 20, begun: []int{1000, 20}},
		"too little": {has: 20*price - 1, status: http.StatusPaymentRequired, code: "insufficient_credit", begun: []int{1000, 20}},
		"nothing":    {status: http.StatusPaymentRequired, code: "insufficient_credit", begun: []int{1000, 20}},
		"a limit": {has: credit.Grid * 100, most: 250, begun: []int{1000, 500, 250}, refuse: func(units int) error {
			if units > 300 {
				return &credit.Refusal{Code: credit.DailyLimit, Needed: 1}
			}
			return nil
		}},
		"no more today": {has: credit.Grid * 100, status: http.StatusTooManyRequests, code: "daily_limit_reached", begun: []int{1000, 500, 250, 125, 62, 31, 20},
			refuse: func(int) error { return &credit.Refusal{Code: credit.DailyLimit, Needed: 1} }},
		"stopped": {has: credit.Grid * 100, status: http.StatusForbidden, code: "account_frozen", begun: []int{1000},
			refuse: func(int) error { return &credit.Refusal{Code: credit.Frozen} }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.ledger.has, w.ledger.refuse = c.has, c.refuse
			if c.most > 0 {
				s, p := w.gets(newDoor(), nil)
				if p.Most != int64(c.most) || s.Most != p.Most || w.ledger.held[p.JTI].Units != c.most {
					t.Errorf("%+v, held %+v", p, w.ledger.held[p.JTI])
				}
			} else {
				w.refuses(w.ask(newDoor(), nil), c.status, c.code)
				if w.rows() != 0 || len(w.ledger.held) != 0 {
					t.Error("something is left of it")
				}
			}
			if !slices.Equal(w.ledger.begun, c.begun) {
				t.Errorf("the ledger was asked for %v, want %v", w.ledger.begun, c.begun)
			}
		})
	}
}

// Whoever deletes the account gets no pass any more, and nothing is left of the ones from before when all are settled.
func TestSomebodyLeaves(t *testing.T) {
	ctx := t.Context()
	w, me := newWorld(t), newDoor()
	_, p := w.gets(me, nil)
	w.kept(entry{"receipt": me.signsFor(p.JTI, 40), "counted": 40})
	w.who.WorkspaceID, w.who.UserID = "33333333-3333-4333-8333-333333333333", "66666666-6666-4666-8666-666666666666"
	all := w.places
	w.places = all[1:]
	w.gets(newDoor(), nil) // it stays: another workspace, and the computer of another owner
	w.who.WorkspaceID, w.who.UserID, w.places = workspace, person, all

	mark := store.NewPostgres(w.pool, time.Now)
	if err := mark.Close(ctx, workspace); err != nil {
		t.Fatal(err)
	}
	w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "model_not_ready")
	if w.rows() != 2 {
		t.Fatalf("%d passes", w.rows())
	}
	if err := w.table.EndWorkspace(ctx, workspace); !errors.Is(err, errNotSettled) {
		t.Errorf("what was used is not charged, and it says %v", err)
	}
	w.kept(entry{"receipt": me.signsFor(p.JTI, 90), "counted": 90})
	w.round()
	w.costs(p.JTI, 40)
	if err := w.table.EndWorkspace(ctx, workspace); err != nil || w.rows() != 1 {
		t.Errorf("%v, %d passes", err, w.rows())
	}

	// A person who has asked in the workspace of somebody else, and the owner of a computer.
	for i, who := range []string{person, "owner-1"} {
		w.who.WorkspaceID = fmt.Sprintf("44444444-4444-4444-8444-44444444444%d", i)
		_, p := w.gets(me, nil)
		if err := w.table.EndPerson(ctx, strings.ToUpper(who)); !errors.Is(err, errNotSettled) {
			t.Errorf("%s: %v", who, err)
		}
		w.round()
		w.costs(p.JTI, 0)
		if err := w.table.EndPerson(ctx, who); err != nil {
			t.Errorf("%s: %v", who, err)
		}
		if err := mark.Close(ctx, who); err != nil {
			t.Fatal(err)
		}
		w.refuses(w.ask(newDoor(), nil), http.StatusServiceUnavailable, "model_not_ready")
		w.who.UserID = "77777777-7777-4777-8777-777777777777"
	}
	if w.rows() != 1 { // the one that stays
		t.Errorf("%d passes are left", w.rows())
	}
	if err := w.table.EndPerson(ctx, ""); err != nil {
		t.Error(err)
	}
}

// Nobody has to wait for a ledger that has given the pass up, and where there never was a pass there is no table.
func TestSomebodyLeavesAndNothingSettles(t *testing.T) {
	ctx, w := t.Context(), newWorld(t)
	w.gets(newDoor(), nil)
	if err := w.table.EndWorkspace(ctx, workspace); !errors.Is(err, errNotSettled) {
		t.Error(err)
	}
	w.later += givenUp + 2*time.Minute
	if err := w.table.EndWorkspace(ctx, workspace); err != nil || w.rows() != 0 {
		t.Errorf("%v, %d passes", err, w.rows())
	}
	if _, err := w.pool.Exec(ctx, `DROP TABLE build_gateway_direct_passes`); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.table.EndWorkspace(ctx, workspace), w.table.EndPerson(ctx, person)); err != nil {
		t.Error(err)
	}
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if err := w.table.EnsureSchema(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
}

// The owner of the account closes it while a pass is on its way: then there is no row, or the end finds it.
func TestACloseWhilePassesArrive(t *testing.T) {
	w := newWorld(t)
	var all sync.WaitGroup
	for i := range 20 {
		id := fmt.Sprintf("44444444-4444-4444-8444-4444444444%02d", i)
		all.Go(func() {
			g := given{jti: newJTI(), workspace: id, key: "ci", run: "r", provider: "p", owner: "o", kind: "ai", most: 1, signs: [32]byte(bytes.Repeat([]byte{1}, 32)), issued: time.Now(), expires: time.Now().Add(time.Minute)}
			if err := w.table.insert(t.Context(), g); err != nil && !errors.Is(err, builds.ErrWorkspaceClosed) {
				t.Error(err)
			}
		})
		all.Go(func() {
			if err := errors.Join(store.NewPostgres(w.pool, time.Now).Close(t.Context(), id), w.accountsAfter(id)); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if w.rows() != 0 {
		t.Errorf("%d passes came after the end", w.rows())
	}
}

// accountsAfter ends the passes of a workspace, as build-gateway does it: again until they are settled.
func (w *world) accountsAfter(id string) error {
	for {
		err := w.table.EndWorkspace(w.t.Context(), id)
		if !errors.Is(err, errNotSettled) {
			return err
		}
		if err := w.accounts.Round(w.t.Context()); err != nil {
			return err
		}
	}
}
