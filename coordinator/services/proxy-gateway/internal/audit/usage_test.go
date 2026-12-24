package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// mood is what NATS or Valkey does with a call.
type mood string

const (
	works   mood = "works"
	refuses mood = "refuses" // NATS is not connected; Valkey takes no write
	silent  mood = "silent"  // no answer: the call ends with its context
	hangs   mood = "hangs"   // NATS: the call does not even end with its context
	late    mood = "late"    // it takes the event, and the answer never comes
	slow    mood = "slow"    // NATS: it needs half of the time that it has
	missing mood = "missing" // Valkey: REDIS_URL is not set
)

const (
	testLimit = 200 * time.Millisecond // for one call
	tooLong   = 40 * testLimit         // nothing here takes more than eight calls when it is right
)

type fakeNATS struct {
	mu    sync.Mutex
	mood  mood
	calls int
	got   []string // workload_ids
}

func (n *fakeNATS) publish(ctx context.Context, _ string, data []byte) error {
	var ev usageEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return err
	}
	n.mu.Lock()
	n.calls++
	m := n.mood
	if m == works || m == late || m == slow {
		n.got = append(n.got, ev.WorkloadID)
	}
	n.mu.Unlock()
	switch m {
	case refuses:
		return errors.New("nats: connection closed")
	case silent, late:
		<-ctx.Done()
		return ctx.Err()
	case hangs:
		select {}
	case slow:
		time.Sleep(testLimit / 2)
	}
	return nil
}

func (n *fakeNATS) set(m mood) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.mood = m
}

// state returns the number of calls, and the events in their order.
func (n *fakeNATS) state() (calls int, got []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.calls, slices.Clone(n.got)
}

func (n *fakeNATS) count(id string) (c int) {
	_, got := n.state()
	for _, have := range got {
		if have == id {
			c++
		}
	}
	return c
}

// fakeValkey answers the commands of a client in place of a server.
type fakeValkey struct {
	mu     sync.Mutex
	mood   mood
	hash   map[string]string
	scan   []string
	writes int
}

func (v *fakeValkey) DialHook(next redis.DialHook) redis.DialHook { return next }

func (v *fakeValkey) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (v *fakeValkey) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		v.mu.Lock()
		m, args := v.mood, cmd.Args()
		scan, reads := cmd.(*redis.ScanCmd)
		if !reads {
			v.writes++
		}
		switch {
		case m == silent, m == refuses && !reads:
		case reads:
			scan.SetVal(v.page(int(args[2].(uint64))))
		case cmd.Name() == "hset":
			for i := 2; i+1 < len(args); i += 2 {
				v.hash[args[i].(string)] = args[i+1].(string)
			}
		case cmd.Name() == "hdel":
			for _, id := range args[2:] {
				delete(v.hash, id.(string))
			}
		}
		v.mu.Unlock()
		switch {
		case m == silent, m == late:
			<-ctx.Done()
			return ctx.Err()
		case m == refuses && !reads:
			return errors.New("READONLY You can't write against a read only replica.")
		}
		return nil
	}
}

// page returns up to 100 events from a place on. As with HSCAN nothing is left out
// that is there all the time, whatever is removed meanwhile.
func (v *fakeValkey) page(from int) (page []string, next uint64) {
	if from == 0 {
		v.scan = v.scan[:0]
		for id := range v.hash {
			v.scan = append(v.scan, id)
		}
		slices.Sort(v.scan)
	}
	to := min(from+100, len(v.scan))
	for _, id := range v.scan[from:to] {
		if body, ok := v.hash[id]; ok {
			page = append(page, id, body)
		}
	}
	if to < len(v.scan) {
		next = uint64(to)
	}
	return page, next
}

func (v *fakeValkey) set(m mood) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.mood = m
}

func (v *fakeValkey) state() (waiting, writes int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.hash), v.writes
}

type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// newTest returns an Emitter whose rounds do not run yet.
func newTest(n *fakeNATS, v *fakeValkey) (*Emitter, *output) {
	out := &output{}
	e := &Emitter{
		logger: slog.New(slog.NewJSONHandler(out, nil)), publish: n.publish, limit: testLimit, pause: testLimit,
		audits: make(chan struct{}, 3), memory: map[string]unsent{}, fraction: map[string]uint64{},
	}
	if v.mood != missing {
		v.hash = map[string]string{}
		e.valkey = redis.NewClient(&redis.Options{})
		e.valkey.AddHook(v)
	}
	return e, out
}

func relay(id string) Relay {
	return Relay{WorkloadID: id, WorkspaceID: "ws", ProviderID: "p", BytesIn: 1000}
}

// fill puts events into Valkey that another proxy-gateway has left there.
func (v *fakeValkey) fill(n int) (ids []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range n {
		id := fmt.Sprintf("kept-%05d", i)
		v.hash[id] = fmt.Sprintf(`{"workload_id":%q}`, id)
		ids = append(ids, id)
	}
	return ids
}

func inTime(t *testing.T, what string, do func()) {
	t.Helper()
	start := time.Now()
	do()
	if took := time.Since(start); took > tooLong {
		t.Errorf("%s took %s", what, took)
	}
}

// Every pair of states: where an event is after its relay, what a crash leaves of
// it, and that it arrives without a crash.
func TestUsageInEveryState(t *testing.T) {
	ctx := context.Background()
	for _, nats := range []mood{works, refuses, silent, hangs, late} {
		for _, valkey := range []mood{works, refuses, silent, late, missing} {
			t.Run(fmt.Sprintf("NATS %s, Valkey %s", nats, valkey), func(t *testing.T) {
				t.Parallel()
				n, v := &fakeNATS{mood: nats}, &fakeValkey{mood: valkey}
				e, _ := newTest(n, v)
				inTime(t, "EmitUsage", func() { e.EmitUsage(relay("one")) })
				waiting, writes := v.state()
				inMemory := nats != works && valkey != works
				if (len(e.memory) == 1) != inMemory {
					t.Errorf("%d events in memory", len(e.memory))
				}
				switch {
				case nats == works:
					if n.count("one") != 1 || writes != 0 {
						t.Errorf("%d times in NATS, %d calls to Valkey", n.count("one"), writes)
					}
				case valkey == works || valkey == late:
					if waiting != 1 {
						t.Errorf("%d events in Valkey", waiting)
					}
				}

				// What another proxy-gateway finds after a crash.
				if valkey != missing {
					other, _ := newTest(&fakeNATS{mood: works}, &fakeValkey{mood: works})
					other.valkey = redis.NewClient(&redis.Options{})
					left := &fakeValkey{mood: works, hash: map[string]string{}}
					v.mu.Lock()
					for id, body := range v.hash {
						left.hash[id] = body
					}
					v.mu.Unlock()
					other.valkey.AddHook(left)
					after := &fakeNATS{mood: works}
					other.publish = after.publish
					if err := other.round(ctx, map[string]struct{}{}); err != nil {
						t.Error(err)
					}
					if got := after.count("one"); got != waiting {
						t.Errorf("after a crash %d events arrive, want %d", got, waiting)
					}
				}

				// No crash, and both work again.
				n.set(works)
				if valkey != missing {
					v.set(works)
				}
				if err := e.round(ctx, map[string]struct{}{}); err != nil {
					t.Error(err)
				}
				if waiting, _ := v.state(); len(e.memory) != 0 || waiting != 0 || n.count("one") == 0 {
					t.Errorf("%d events in memory, %d in Valkey, %d times in NATS", len(e.memory), waiting, n.count("one"))
				}
			})
		}
	}
}

// Only the first event waits for a NATS that does not answer, and none waits for
// the rounds.
func TestUsageGoesWhereItWorks(t *testing.T) {
	n, v := &fakeNATS{mood: silent}, &fakeValkey{mood: works}
	e, _ := newTest(n, v)
	for i := range 3 {
		e.EmitUsage(relay(fmt.Sprint(i)))
	}
	waiting, _ := v.state()
	if calls, _ := n.state(); calls != 1 || waiting != 3 {
		t.Errorf("%d calls to NATS, %d events in Valkey", calls, waiting)
	}
	n.set(works)
	v.set(refuses)
	e.EmitUsage(relay("back"))
	_, before := v.state()
	e.EmitUsage(relay("again"))
	if _, writes := v.state(); n.count("back") != 1 || n.count("again") != 1 || writes != before {
		t.Errorf("NATS works again and has not got all, or Valkey got %d more calls", writes-before)
	}
}

// Valkey answers and takes no write. What waits there is sent once by each
// proxy-gateway, and both forget it as soon as it is removed by one of them.
func TestUsageThatValkeyDoesNotLetGo(t *testing.T) {
	ctx := context.Background()
	n, v := &fakeNATS{mood: works}, &fakeValkey{mood: works}
	e, _ := newTest(n, v)
	ids := v.fill(250)
	v.set(refuses)
	others := &fakeNATS{mood: works}
	other, _ := newTest(others, &fakeValkey{mood: missing})
	other.valkey = e.valkey
	sent, otherSent := map[string]struct{}{}, map[string]struct{}{}
	for range 3 {
		_, before := v.state()
		err := e.round(ctx, sent)
		if err == nil || !strings.Contains(err.Error(), "READONLY") {
			t.Errorf("the round says %v", err)
		}
		if _, writes := v.state(); writes-before > 3 {
			t.Errorf("%d calls for three pages that Valkey refuses", writes-before)
		}
		_ = other.round(ctx, otherSent)
	}
	if len(sent) != len(ids) || len(otherSent) != len(ids) {
		t.Errorf("%d and %d events are remembered, want %d", len(sent), len(otherSent), len(ids))
	}
	e.EmitUsage(relay("new"))
	if n.count("new") != 1 {
		t.Error("new usage waits for Valkey")
	}

	v.set(works)
	for _, round := range []error{e.round(ctx, sent), other.round(ctx, otherSent)} {
		if round != nil {
			t.Error(round)
		}
	}
	if waiting, _ := v.state(); waiting != 0 || len(sent) != 0 || len(otherSent) != 0 {
		t.Errorf("%d events in Valkey, %d and %d are remembered", waiting, len(sent), len(otherSent))
	}
	for _, id := range ids {
		if n.count(id) != 1 || others.count(id) != 1 {
			t.Fatalf("%s was sent %d and %d times", id, n.count(id), others.count(id))
		}
	}
}

// What is only in memory does not wait until all of Valkey is sent.
func TestMemoryGoesFirst(t *testing.T) {
	n, v := &fakeNATS{mood: works}, &fakeValkey{mood: works}
	e, _ := newTest(n, v)
	v.fill(1000)
	v.set(refuses)
	first := true
	e.publish = func(ctx context.Context, subject string, data []byte) error {
		if first { // the first page is on its way
			first = false
			e.memory["memory"] = unsent{body: `{"workload_id":"memory"}`, left: true}
		}
		return n.publish(ctx, subject, data)
	}
	_ = e.round(context.Background(), map[string]struct{}{})
	_, got := n.state()
	if at := slices.Index(got, "memory"); at != 100 {
		t.Errorf("it was sent as number %d, want 100", at)
	}
}

// With a slow NATS a round ends all the same, and the next one goes on.
func TestARoundEnds(t *testing.T) {
	n, v := &fakeNATS{mood: slow}, &fakeValkey{mood: works}
	e, _ := newTest(n, v)
	v.fill(1000)
	inTime(t, "a round", func() {
		if err := e.round(context.Background(), map[string]struct{}{}); err == nil {
			t.Error("it says that nothing waits any more")
		}
	})
	_, got := n.state()
	if waiting, _ := v.state(); waiting != 1000-len(got) || len(got) == 0 {
		t.Errorf("%d events in NATS, %d in Valkey", len(got), waiting)
	}
}

func TestClose(t *testing.T) {
	lost := func(out *output) int { return strings.Count(out.String(), "proxy usage was not stored") }
	for _, nats := range []mood{refuses, silent, hangs} {
		for _, valkey := range []mood{refuses, silent, missing} {
			t.Run(fmt.Sprintf("NATS %s, Valkey %s", nats, valkey), func(t *testing.T) {
				t.Parallel()
				e, out := newTest(&fakeNATS{mood: nats}, &fakeValkey{mood: valkey})
				e.start(e.publish)
				for i := range 3 {
					e.EmitUsage(relay(fmt.Sprint("w", i)))
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*testLimit)
				defer cancel()
				inTime(t, "Close", func() { e.Close(ctx) })
				if ctx.Err() == nil {
					t.Error("Close gave up too early")
				}
				e.EmitUsage(relay("w3")) // of a connection that was cut
				if text := out.String(); lost(out) != 4 || !strings.Contains(text, "w0") || !strings.Contains(text, "w3") {
					t.Errorf("%d events in the log:\n%s", lost(out), text)
				}
			})
		}
	}
	t.Run("NATS comes back", func(t *testing.T) {
		n := &fakeNATS{mood: refuses}
		e, out := newTest(n, &fakeValkey{mood: missing})
		e.start(n.publish)
		e.EmitUsage(relay("one"))
		time.AfterFunc(3*testLimit, func() { n.set(works) })
		inTime(t, "Close", func() { e.Close(context.Background()) })
		if n.count("one") != 1 || lost(out) != 0 {
			t.Errorf("%d times in NATS:\n%s", n.count("one"), out)
		}
	})
	t.Run("usage in Valkey can stay there", func(t *testing.T) {
		v := &fakeValkey{mood: works}
		e, out := newTest(&fakeNATS{mood: refuses}, v)
		e.start(e.publish)
		e.EmitUsage(relay("one"))
		inTime(t, "Close", func() { e.Close(context.Background()) })
		if waiting, _ := v.state(); waiting != 1 || lost(out) != 0 {
			t.Errorf("%d events in Valkey:\n%s", waiting, out)
		}
	})
}

// A full memory costs nothing while one of the two stores works, and otherwise the
// event leaves a trace.
func TestMemoryIsLimited(t *testing.T) {
	n := &fakeNATS{mood: works}
	e, out := newTest(n, &fakeValkey{mood: missing})
	for i := range usageMemory {
		e.memory[fmt.Sprint(i)] = unsent{body: `{"workload_id":"old"}`, left: true}
	}
	e.EmitUsage(relay("in time"))
	if n.count("in time") != 1 || strings.Contains(out.String(), "in time") {
		t.Errorf("%d times in NATS: %s", n.count("in time"), out)
	}
	n.set(refuses)
	e.EmitUsage(relay("too much"))
	if !strings.Contains(out.String(), "too much") || len(e.memory) != usageMemory {
		t.Errorf("%d in memory, no trace of it: %s", len(e.memory), out)
	}
	n.set(slow) // what is stored makes room before the others are
	err := e.storeMemory()
	if left := usageMemory - len(e.memory); err == nil || left == 0 {
		t.Errorf("%d events have left the memory: %v", left, err)
	}
}

// Nobody waits for the audit, only a few entries hang at once, and Close lets those
// on their way arrive.
func TestAuditBesideTheRelay(t *testing.T) {
	var arrived atomic.Int32
	free := make(chan struct{})
	e, _ := newTest(&fakeNATS{mood: works}, &fakeValkey{mood: missing})
	e.start(func(context.Context, string, []byte) error {
		<-free
		arrived.Add(1)
		return nil
	})
	start := time.Now()
	for range 10 {
		e.EmitAudit(context.Background(), AuditEvent{EventKind: "relay_started"})
	}
	if took := time.Since(start); took > testLimit {
		t.Errorf("a customer waits %s", took)
	}
	time.AfterFunc(testLimit, func() { close(free) })
	inTime(t, "Close", func() { e.Close(context.Background()) })
	if n := arrived.Load(); n != 3 {
		t.Errorf("%d entries arrived, want 3", n)
	}
}
