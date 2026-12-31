//go:build integration

package startup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// letters returns the dead letters that are there, oldest first.
func letters(t *testing.T, js jetstream.JetStream) (list []*jetstream.RawStreamMsg) {
	t.Helper()
	ctx := context.Background()
	s, err := js.Stream(ctx, "DEADLETTERS")
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	info := s.CachedInfo().State
	for n := info.FirstSeq; n > 0 && n <= info.LastSeq; n++ {
		m, err := s.GetMsg(ctx, n)
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, m)
	}
	return list
}

// done waits until a consumer has settled everything that its stream has.
func done(t *testing.T, js jetstream.JetStream, stream, consumer string) {
	t.Helper()
	s, err := js.Stream(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, consumer+" to be done", func() bool {
		c, err := js.Consumer(context.Background(), stream, consumer)
		return err == nil && c.CachedInfo().AckFloor.Stream >= s.CachedInfo().State.LastSeq
	})
}

// What Client.Consume makes of each answer of a handler.
func TestDeadLetters(t *testing.T) {
	t.Parallel()
	const mark = "someone@example.org"
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js := admin(t, addr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := open(t, addr, natsconn.Billing, natsconn.DeadLetters)
	limited := natsconn.Consumer{Name: "limited", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Tries: 3, Pause: 10 * time.Millisecond}
	endless := limited
	endless.Name, endless.Tries = "endless", 0

	var mu sync.Mutex
	tries := map[string]int{}
	tried := func(what string) int { mu.Lock(); defer mu.Unlock(); return tries[what] }
	handler := func(name string) func(context.Context, jetstream.Msg) error {
		return func(_ context.Context, m jetstream.Msg) error {
			what := string(m.Data())
			mu.Lock()
			defer mu.Unlock()
			tries[name+" "+what]++
			switch n := tries[name+" "+what]; {
			case what == "unusable" && name == "limited":
				return fmt.Errorf("around it: %w", natsconn.Unusable{Reason: "the reason"})
			case what == "later" && n < 3, what == "never" && (name == "limited" || n < 20):
				return errors.New("a value of the event: " + mark)
			}
			return nil
		}
	}
	for _, what := range []string{"fine", "unusable", "later", "never"} {
		eventually(t, "the event to be stored", func() bool { return c.Publish(ctx, "BILLING.metering."+what, []byte(what)) == nil })
	}
	go c.Consume(ctx, limited, handler("limited"))
	go c.Consume(ctx, endless, handler("endless"))
	done(t, js, "BILLING", "limited")
	done(t, js, "BILLING", "endless")

	for what, want := range map[string]int{
		"limited fine": 1, "limited unusable": 1, "limited later": 3, "limited never": 3,
		"endless later": 3, "endless never": 20,
	} {
		if got := tried(what); got != want {
			t.Errorf("%s: tried %d times, want %d", what, got, want)
		}
	}
	got := map[string]string{}
	for _, l := range letters(t, js) {
		got[string(l.Data)] = strings.Join([]string{l.Subject, l.Header.Get("Iogrid-Consumer"), l.Header.Get("Iogrid-Stream"),
			l.Header.Get("Iogrid-Sequence"), l.Header.Get("Iogrid-Subject"), l.Header.Get("Iogrid-Reason")}, " | ")
	}
	for what, want := range map[string]string{
		"unusable": "iogrid.deadletter.limited | limited | BILLING | 2 | BILLING.metering.unusable | the reason",
		"never":    "iogrid.deadletter.limited | limited | BILLING | 4 | BILLING.metering.never | given up after 3 tries, the log of the service has their errors",
	} {
		if got[what] != want {
			t.Errorf("the letter of %q is\n%q, want\n%q", what, got[what], want)
		}
	}
	if len(got) != 2 {
		t.Errorf("the letters are %v", got)
	}
}

// The letter is stored first. While it cannot be, the event waits, and nothing is lost
// or there twice.
func TestDeadLetterThatCannotBeStored(t *testing.T) {
	t.Parallel()
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	full := jetstream.StreamConfig{Name: "DEADLETTERS", Subjects: []string{"iogrid.deadletter.>"}, MaxMsgSize: 4}
	if _, err := js.CreateStream(ctx, full); err != nil {
		t.Fatal(err)
	}
	c := open(t, addr, natsconn.Billing, natsconn.DeadLetters)
	seen := make(chan uint64, 1000)
	consumer := natsconn.Consumer{Name: "test", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Pause: 200 * time.Millisecond}
	go c.Consume(ctx, consumer, func(_ context.Context, m jetstream.Msg) error {
		meta, err := m.Metadata()
		if err != nil {
			return err
		}
		seen <- meta.NumDelivered
		return natsconn.Unusable{Reason: "the reason"}
	})
	eventually(t, "the event to be stored", func() bool { return c.Publish(ctx, "BILLING.metering.x", []byte("the event")) == nil })
	var first time.Time
	for n := uint64(0); n < 5; {
		select {
		case n = <-seen:
		case <-time.After(30 * time.Second):
			t.Fatalf("delivered %d times and no more", n)
		}
		if n == 1 {
			first = time.Now()
		}
	}
	if d := time.Since(first); d < 4*consumer.Pause {
		t.Errorf("the event did not wait between two tries: five in %s", d)
	}
	if l := letters(t, js); len(l) != 0 {
		t.Fatalf("%d letters in a stream that takes none", len(l))
	}
	full.MaxMsgSize = -1
	if _, err := js.UpdateStream(ctx, full); err != nil {
		t.Fatal(err)
	}
	done(t, js, "BILLING", "test")
	if l := letters(t, js); len(l) != 1 || string(l[0].Data) != "the event" {
		t.Fatalf("the letters are %v", l)
	}
	// As when the end of the event did not arrive: it is delivered once more.
	again := func() {
		t.Helper()
		if err := js.DeleteConsumer(ctx, "BILLING", "test"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the event to come again", func() bool {
			select {
			case n := <-seen:
				return n == 1
			default:
				return false
			}
		})
		done(t, js, "BILLING", "test")
	}
	again()
	if l := letters(t, js); len(l) != 1 {
		t.Errorf("%d letters for one event", len(l))
	}
	// Somebody has removed the stream of the letters: it is made again.
	if err := js.DeleteStream(ctx, "DEADLETTERS"); err != nil {
		t.Fatal(err)
	}
	again()
	if l := letters(t, js); len(l) != 1 {
		t.Errorf("%d letters in the new stream", len(l))
	}
}

// The numbers begin at 1 again in a stream that somebody removed, while the other stream
// remembers for two minutes what it got under them.
func TestStreamMadeAnewLosesNoEvent(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"DEADLETTERS", "BILLING"} {
		t.Run(gone, func(t *testing.T) { t.Parallel(); streamMadeAnew(t, gone) })
	}
}

func streamMadeAnew(t *testing.T, gone string) {
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js := admin(t, addr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := open(t, addr, natsconn.Billing, natsconn.DeadLetters)
	var mu sync.Mutex
	broken, stored := true, map[string]int{}
	set := func(b bool) { mu.Lock(); defer mu.Unlock(); broken = b }
	consumer := natsconn.Consumer{Name: "test", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Pause: 10 * time.Millisecond}
	go c.Consume(ctx, consumer, func(_ context.Context, m jetstream.Msg) error {
		mu.Lock()
		defer mu.Unlock()
		if broken {
			return natsconn.Unusable{Reason: "the reason"}
		}
		stored[string(m.Data())]++
		return nil
	})
	round := func(event string) {
		t.Helper()
		set(true)
		eventually(t, "the event to be sent", func() bool { return c.Publish(ctx, "BILLING.metering.x", []byte(event)) == nil })
		eventually(t, "the letter of the "+event, func() bool { return len(letters(t, js)) == 1 })
		set(false)
		if err := c.Replay(ctx, letters(t, js)[0].Sequence, "test", "repaired"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the "+event+" to be stored", func() bool { mu.Lock(); defer mu.Unlock(); return stored[event] == 1 })
	}
	round("first")
	if err := js.DeleteStream(ctx, gone); err != nil {
		t.Fatal(err)
	}
	round("second")
}

// A handler that hangs is cut off, and the events behind it go on.
func TestHandlerThatHangs(t *testing.T) {
	t.Parallel()
	addr := freeport.Addr(t)
	openNATS(t, addr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := open(t, addr, natsconn.Billing, natsconn.DeadLetters)
	for _, what := range []string{"hangs", "behind it"} {
		eventually(t, "the event to be sent", func() bool { return c.Publish(ctx, "BILLING.metering.x", []byte(what)) == nil })
	}
	behind := make(chan struct{}, 1)
	go c.Consume(ctx, natsconn.Consumer{Name: "test", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Pause: time.Minute},
		func(hctx context.Context, m jetstream.Msg) error {
			if string(m.Data()) == "hangs" {
				<-hctx.Done()
				return hctx.Err()
			}
			behind <- struct{}{}
			return nil
		})
	select {
	case <-behind:
	case <-time.After(25 * time.Second):
		t.Error("the event behind one that hangs was not delivered")
	}
}

// The letter is the only record of the event until the event is in its stream again.
func TestReplayThatIsNotTakenKeepsTheLetter(t *testing.T) {
	t.Parallel()
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	c := open(t, addr, natsconn.Billing, natsconn.DeadLetters)
	billing := streamConfig(t, js, "BILLING")
	go c.Consume(ctx, natsconn.Consumer{Name: "test", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Pause: 10 * time.Millisecond},
		func(context.Context, jetstream.Msg) error { return natsconn.Unusable{Reason: "the reason"} })
	eventually(t, "the event to be sent", func() bool { return c.Publish(ctx, "BILLING.metering.x", []byte("the event")) == nil })
	eventually(t, "its letter", func() bool { return len(letters(t, js)) == 1 })
	full := billing
	full.MaxMsgSize = 1
	if _, err := js.UpdateStream(ctx, full); err != nil {
		t.Fatal(err)
	}
	if err := c.Replay(ctx, 1, "test", "repaired"); err == nil {
		t.Error("the stream did not take the event, and the replay says that all is well")
	}
	if l := letters(t, js); len(l) != 1 || l[0].Sequence != 1 {
		t.Errorf("the letters are %v", l)
	}
	// Nor does it go without a record of who does it.
	if _, err := js.UpdateStream(ctx, billing); err != nil {
		t.Fatal(err)
	}
	if err := js.DeleteStream(ctx, "AUDIT"); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatal(err)
	}
	audit := jetstream.StreamConfig{Name: "AUDIT", Subjects: []string{"iogrid.audit.>"}, MaxMsgSize: 1}
	if _, err := js.CreateStream(ctx, audit); err != nil {
		t.Fatal(err)
	}
	if err := c.Replay(ctx, 1, "test", "repaired"); err == nil {
		t.Error("nobody will know who did it, and the replay says that all is well")
	}
	if n := streamState(t, js, "BILLING").Msgs; n != 1 || len(letters(t, js)) != 1 {
		t.Errorf("without the record %d events and %d letters", n, len(letters(t, js)))
	}
}

// Two replays of one letter, as when the first could not take it away: one event.
func TestReplayTwiceIsSentOnce(t *testing.T) {
	t.Parallel()
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	for _, s := range []jetstream.StreamConfig{
		{Name: "DEADLETTERS", Subjects: []string{"iogrid.deadletter.>"}, DenyDelete: true},
		{Name: "BILLING", Subjects: []string{"BILLING.metering.>"}},
	} {
		if _, err := js.CreateStream(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	letter := nats.NewMsg("iogrid.deadletter.x")
	letter.Header.Set("Iogrid-Subject", "BILLING.metering.x")
	if _, err := js.PublishMsg(ctx, letter); err != nil {
		t.Fatal(err)
	}
	c := open(t, addr, natsconn.DeadLetters)
	for range 2 {
		if err := c.Replay(ctx, 1, "test", "repaired"); err == nil {
			t.Error("the letter is still there, and the replay says that all is well")
		}
	}
	if n := streamState(t, js, "BILLING").Msgs; n != 1 {
		t.Errorf("sent %d times", n)
	}
}

func streamState(t *testing.T, js jetstream.JetStream, name string) jetstream.StreamState {
	t.Helper()
	s, err := js.Stream(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return s.CachedInfo().State
}

func deleteLetter(js jetstream.JetStream, number uint64) error {
	s, err := js.Stream(context.Background(), "DEADLETTERS")
	if err != nil {
		return err
	}
	return s.DeleteMsg(context.Background(), number)
}

func usage(workload, kind string) string {
	b, err := json.Marshal(map[string]any{
		"workload_id": workload, "workspace_id": uuid.NewString(), "workload_type": kind,
		"quantity": 7, "cost_cents": 1, "recorded_at": "2026-12-25T00:00:00Z",
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// command runs `billing-svc dead-letters` with the settings of r, as an operator does it.
func (r *run) command(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(r.cmd.Path, append([]string{"dead-letters"}, args...)...)
	cmd.Env = r.cmd.Env
	var out, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &log
	err := cmd.Run()
	_, _ = io.WriteString(&r.out, log.String()) // silent looks at it, too
	return out.String(), err
}

func (r *run) get(t *testing.T, path string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+r.health+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+r.value["IOGRID_SERVICE_TOKEN"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s (%v)", path, resp.StatusCode, b, err)
	}
	return string(b)
}

// alarms returns the texts of the open alarms about dead letters.
func (r *run) alarms(t *testing.T) []string { t.Helper(); return r.alarmsOf(t, "dead_letter") }

func (r *run) alarmsOf(t *testing.T, kind string) (texts []string) {
	t.Helper()
	var answer struct {
		Alarms []struct{ Kind, Reference, Text string }
	}
	if err := json.Unmarshal([]byte(r.get(t, "/v1/alarms")), &answer); err != nil {
		t.Fatal(err)
	}
	for _, a := range answer.Alarms {
		if a.Kind == kind {
			texts = append(texts, a.Reference+": "+a.Text)
		}
	}
	slices.Sort(texts)
	return texts
}

// Usage that billing-svc cannot store is put aside with an alarm, comes back when
// somebody plays it in, and counts once. Usage that it cannot store now waits.
func TestUsageThatCannotBeStored(t *testing.T) {
	t.Parallel()
	const mark = "someone@example.org"
	w := newWorld(t)
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	billing := find(t, w, "billing-svc", "letters", addr)
	billing.start(t, "billing-svc")
	billing.ready(t)
	streamConfig(t, js, "BILLING")
	if out, err := billing.command(t); err != nil || out != "" {
		t.Errorf("without a letter: %q, %v", out, err)
	}
	eventually(t, "the number of letters to be there as 0", func() bool {
		return strings.Contains(billing.get(t, "/metrics"), `iogrid_dead_letters_total{consumer="billing-svc-metering"} 0`)
	})
	send := func(event string) {
		t.Helper()
		if _, err := js.Publish(ctx, "BILLING.metering.test", []byte(event)); err != nil {
			t.Fatal(err)
		}
	}
	count := func(workload string) int64 {
		t.Helper()
		return billing.query(t, "SELECT count(*) FROM usage_event WHERE workload_id = $1", workload)[0][0].(int64)
	}

	// A rule that the database gets for the test, so that it can be taken away again.
	billing.query(t, "ALTER TABLE usage_event ADD CONSTRAINT no_gpu CHECK (workload_type <> 'GPU')")
	fine, refused, waits := uuid.NewString(), uuid.NewString(), uuid.NewString()
	bad := []string{"not JSON " + mark, usage(mark, "DOCKER"), usage(uuid.NewString(), mark+"\x00"), usage(refused, "GPU")}
	for _, event := range append(slices.Clone(bad), usage(fine, "DOCKER")) {
		send(event)
	}
	done(t, js, "BILLING", "billing-svc-metering")
	if n := count(fine); n != 1 {
		t.Errorf("the usage after them is there %d times", n)
	}
	reasons := []string{
		"it is not JSON of the agreed form", "workload_id is not a UUID", "the database refuses it, SQLSTATE 22021",
		"the database refuses it, SQLSTATE 23514 usage_event no_gpu",
	}
	got := letters(t, js)
	if len(got) != 4 {
		t.Fatalf("%d letters, want 4:\n%s", len(got), &billing.out)
	}
	for i, event := range bad {
		if reason := got[i].Header.Get("Iogrid-Reason"); string(got[i].Data) != event || reason != reasons[i] {
			t.Errorf("letter %d is %q with the reason %q, want %q with %q", i, got[i].Data, reason, event, reasons[i])
		}
	}

	eventually(t, "the alarm", func() bool { return len(billing.alarms(t)) > 0 })
	done(t, js, "DEADLETTERS", "billing-svc-dead-letters")
	alarms, today := billing.alarms(t), time.Now().UTC().Format(time.DateOnly)
	if len(alarms) != 1 || !strings.HasPrefix(alarms[0], "billing-svc-metering "+today+": billing-svc-metering could not use an event of BILLING.metering.test") ||
		!strings.Contains(alarms[0], "as dead letter 1: it is not JSON of the agreed form.") {
		t.Errorf("the alarms are %q", alarms)
	}
	if m := billing.get(t, "/metrics"); !strings.Contains(m, `iogrid_dead_letters_total{consumer="billing-svc-metering"} 4`) {
		t.Errorf("the number is not in the measurements:\n%s", m)
	}

	// Closed too early: the next letter of the day opens the alarm again, also when the
	// database cannot take the alarm at the first try.
	billing.query(t, "UPDATE alarm SET closed_at = now(), closed_by = 'somebody'")
	if a := billing.alarms(t); len(a) != 0 {
		t.Errorf("closed, and still there: %q", a)
	}
	billing.query(t, "ALTER TABLE alarm RENAME TO alarm_away")
	send(bad[1])
	eventually(t, "a second try of the alarm", func() bool {
		c, err := js.Consumer(ctx, "DEADLETTERS", "billing-svc-dead-letters")
		return err == nil && c.CachedInfo().NumRedelivered == 1
	})
	billing.query(t, "ALTER TABLE alarm_away RENAME TO alarm")
	eventually(t, "the alarm to be open again", func() bool {
		a := billing.alarms(t)
		return len(a) == 1 && strings.Contains(a[0], "as dead letter 5: workload_id is not a UUID.")
	})
	if err := deleteLetter(js, 5); err != nil {
		t.Fatal(err)
	}

	list, err := billing.command(t)
	if lines := strings.Split(strings.TrimSpace(list), "\n"); err != nil || len(lines) != 4 ||
		!strings.HasPrefix(lines[3], "4  ") || !strings.HasSuffix(lines[3], reasons[3]) || strings.Contains(list, mark) {
		t.Errorf("the list is (%v)\n%s", err, list)
	}
	if out, err := billing.command(t, "show", "2"); err != nil || out != bad[1]+"\n" {
		t.Errorf("show: %q, %v", out, err)
	}
	for _, args := range [][]string{
		{"away", "4"}, {"show"}, {"show", "-1"}, {"show", "99"}, {"replays", "4"},
		{"replay"}, {"replay", "4"}, {"replay", "test", "4"}, {"replay", "test", "repaired"}, {"replay", "test", "repaired", "99"},
		{"replay", "test", "repaired", "4", "x"}, // not a part of it either
		{"replay", "3", "repaired", "4"}, {"replay", mark, "repaired", "4"}, {"replay", "", "repaired", "4"},
		{"replay", "test", "3", "4"}, {"replay", "test", "", "4"}, {"replay", "test", strings.Repeat("a", 301), "4"},
		{"replay", "test", "for " + mark, "4"}, {"replay", "test", "of 203.0.113.7:4", "4"}, {"replay", "test", "of 2001:db8::7", "4"},
	} {
		if out, err := billing.command(t, args...); err == nil {
			t.Errorf("%q: %q and no error", args, out)
		}
	}
	if out, err := billing.command(t, "replays"); err != nil || out != "" || len(letters(t, js)) != 4 {
		t.Errorf("after refused replays: %q, %v and %d letters", out, err, len(letters(t, js)))
	}

	// Too early, it is a new letter. After the repair it is stored, and a second time
	// it counts no more.
	again := func(number string) {
		t.Helper()
		if out, err := billing.command(t, "replay", "some.body", "the rule is gone", number); err != nil || out != "" {
			t.Fatalf("replay %s: %q, %v\n%s", number, out, err, &billing.out)
		}
		done(t, js, "BILLING", "billing-svc-metering")
	}
	event := bad[3]
	again("4")
	if l := letters(t, js); len(l) != 4 || l[3].Sequence != 6 || string(l[3].Data) != event {
		t.Fatalf("after a replay that was too early: %v", l)
	}
	billing.query(t, "ALTER TABLE usage_event DROP CONSTRAINT no_gpu")
	again("6")
	if n, l := count(refused), letters(t, js); n != 1 || len(l) != 3 {
		t.Errorf("after the replay the usage is there %d times, with %d letters", n, len(l))
	}
	list, err = billing.command(t, "replays")
	lines := strings.Split(strings.TrimSpace(list), "\n")
	if err != nil || len(lines) != 2 {
		t.Fatalf("the replays are (%v)\n%s", err, list)
	}
	for i, number := range []string{"4", "6"} {
		at, rest, _ := strings.Cut(lines[i], "  ")
		when, err := time.Parse(time.RFC3339, at)
		if err != nil || time.Since(when).Abs() > time.Minute ||
			rest != "some.body  letter "+number+" of billing-svc-metering ("+reasons[3]+"): the rule is gone" {
			t.Errorf("replay %d is %q", i, lines[i])
		}
	}
	send(event)
	done(t, js, "BILLING", "billing-svc-metering")
	if n, l := count(refused), letters(t, js); n != 1 || len(l) != 3 {
		t.Errorf("sent once more, the usage is there %d times, with %d letters", n, len(l))
	}

	// The table is away for a while, as before a migration.
	billing.query(t, "ALTER TABLE usage_event RENAME TO usage_event_away")
	send(usage(waits, "DOCKER"))
	eventually(t, "a second try", func() bool {
		c, err := js.Consumer(ctx, "BILLING", "billing-svc-metering")
		return err == nil && c.CachedInfo().NumRedelivered == 1
	})
	billing.query(t, "ALTER TABLE usage_event_away RENAME TO usage_event")
	eventually(t, "the usage to be stored", func() bool { return count(waits) == 1 })
	if l := letters(t, js); len(l) != 3 {
		t.Errorf("%d letters: a reason that passes made one", len(l))
	}
	if a := billing.alarmsOf(t, "event_waits"); len(a) != 0 {
		t.Errorf("an alarm after less than an hour: %q", a)
	}
	billing.stop(t)
	billing.marks["a value of an event"] = mark
	billing.silent(t)
}

// The first event of a workload is the one that counts. One that does not say how much, or says less than nothing, is put
// aside, and the right one after it is stored. One that says 0 is right.
func TestUsageThatDoesNotSayHowMuch(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	billing := find(t, w, "billing-svc", "amounts", addr)
	billing.start(t, "billing-svc")
	billing.ready(t)
	streamConfig(t, js, "BILLING")
	send := func(event string) {
		t.Helper()
		if _, err := js.Publish(ctx, "BILLING.metering.test", []byte(event)); err != nil {
			t.Fatal(err)
		}
		done(t, js, "BILLING", "billing-svc-metering")
	}
	stored := func(workload string) string {
		t.Helper()
		return fmt.Sprint(billing.query(t, "SELECT quantity, cost_cents FROM usage_event WHERE workload_id = $1", workload))
	}
	number, right := `"quantity":7`, `"cost_cents":1`
	for i, c := range []struct{ field, instead, reason string }{
		{number, `"amount":7`, "quantity is missing"},
		{number, `"quantity":-7`, "quantity is negative"},
		{right, `"cost":1`, "cost_cents is missing"},
		{right, `"cost_cents":-1`, "cost_cents is negative"},
	} {
		workload := uuid.NewString()
		event := usage(workload, "DOCKER")
		bad := strings.Replace(event, c.field, c.instead, 1)
		send(bad)
		if got := stored(workload); got != "[]" {
			t.Errorf("%s, and it is stored as %s", c.reason, got)
		}
		l := letters(t, js)
		if len(l) != i+1 || string(l[i].Data) != bad || l[i].Header.Get("Iogrid-Reason") != c.reason {
			t.Fatalf("%s: the letters are %v", c.reason, l)
		}
		for range 2 {
			send(event)
		}
		if got := stored(workload); got != "[[7 1]]" {
			t.Errorf("%s: the right event after it is stored as %s", c.reason, got)
		}
	}
	workload := uuid.NewString()
	send(strings.NewReplacer(number, `"quantity":0`, right, `"cost_cents":0`).Replace(usage(workload, "DOCKER")))
	if got, l := stored(workload), letters(t, js); got != "[[0 0]]" || len(l) != 4 {
		t.Errorf("an event that says 0 is stored as %s, with %d letters", got, len(l))
	}
	eventually(t, "the alarm", func() bool { return len(billing.alarms(t)) == 1 })
	billing.stop(t)
}

// Usage that is tried again and again for too long raises an alarm, once a day. What is
// stored, and a stream without a consumer, raises none, also when the service itself was
// away for longer.
func TestUsageThatWaitsTooLong(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	billing := find(t, w, "billing-svc", "waits", addr)
	billing.env["IOGRID_ALARM_EVENT_WAITS"] = "1s"
	billing.start(t, "billing-svc")
	billing.ready(t)
	streamConfig(t, js, "BILLING")
	if _, err := js.Publish(ctx, "BILLING.metering.test", []byte(usage(uuid.NewString(), "DOCKER"))); err != nil {
		t.Fatal(err)
	}
	done(t, js, "BILLING", "billing-svc-metering")
	time.Sleep(12 * time.Second) // longer than a round
	if a := billing.alarmsOf(t, "event_waits"); len(a) != 0 {
		t.Errorf("nothing waits, and the alarms are %q", a)
	}
	billing.stop(t)
	if _, err := js.Publish(ctx, "BILLING.metering.test", []byte(usage(uuid.NewString(), "DOCKER"))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	billing.start(t, "billing-svc")
	billing.ready(t)
	done(t, js, "BILLING", "billing-svc-metering")
	time.Sleep(12 * time.Second)
	if a := billing.alarmsOf(t, "event_waits"); len(a) != 0 {
		t.Errorf("the service was away, and the alarms are %q", a)
	}
	billing.query(t, "ALTER TABLE usage_event RENAME TO usage_event_away")
	ack, err := js.Publish(ctx, "BILLING.metering.test", []byte(usage(uuid.NewString(), "DOCKER")))
	if err != nil {
		t.Fatal(err)
	}
	s, err := js.Stream(ctx, "BILLING")
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.GetMsg(ctx, ack.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the alarm", func() bool { return len(billing.alarmsOf(t, "event_waits")) > 0 })
	want := "billing-svc-metering " + time.Now().UTC().Format(time.DateOnly) + ": billing-svc-metering has not stored an event of BILLING.metering.> that is there since " + m.Time.UTC().Format(time.RFC3339)
	if a := billing.alarmsOf(t, "event_waits"); len(a) != 1 || !strings.HasPrefix(a[0], want) {
		t.Errorf("the alarms are %q, want\n%q", a, want)
	}
	billing.stop(t)
}

// billing-svc watches the blocks of providers-svc as well. The rest of the stream AUDIT is
// for nobody and waits for nobody.
func TestBlockThatWaitsTooLong(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	providers, billing := find(t, w, "providers-svc", "away", addr), find(t, w, "billing-svc", "watches", addr)
	billing.env["IOGRID_ALARM_EVENT_WAITS"] = "1s"
	providers.start(t, "providers-svc")
	providers.ready(t)
	streamConfig(t, js, "AUDIT")
	done(t, js, "AUDIT", "providers-svc-abuse-bridge")
	providers.stop(t)
	billing.start(t, "billing-svc")
	billing.ready(t)
	for _, c := range []struct {
		event string
		want  int
	}{{"relay_started", 0}, {"abuse_flagged", 1}} {
		if _, err := js.Publish(ctx, "iogrid.audit.proxy."+c.event, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(23 * time.Second) // longer than two rounds
		if a := billing.alarmsOf(t, "event_waits"); len(a) != c.want || c.want > 0 && !strings.HasPrefix(a[0], "providers-svc-abuse-bridge ") {
			t.Errorf("after %s the alarms are %q, want %d", c.event, a, c.want)
		}
	}
	billing.stop(t)
}

// A block comes twice into the feed of a provider when the stream delivers it twice, unless
// it is known. One that nobody can read is put aside, and billing-svc raises the alarm.
func TestBlockThatCannotBeShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	providers, billing := find(t, w, "providers-svc", "letters", addr), find(t, w, "billing-svc", "alarms", addr)
	providers.start(t, "providers-svc")
	providers.ready(t)
	streamConfig(t, js, "AUDIT")
	provider := uuid.NewString()
	block := fmt.Sprintf(`{"id":%q,"timestamp":"2026-12-25T00:00:00Z","provider_id":%q,"event_kind":"abuse_flagged","destination":"example.com:443"}`, uuid.NewString(), provider)
	for _, event := range []string{block, `{"provider_id":"nobody"}`, block} {
		if _, err := js.Publish(ctx, "iogrid.audit.proxy.abuse_flagged", []byte(event)); err != nil {
			t.Fatal(err)
		}
	}
	done(t, js, "AUDIT", "providers-svc-abuse-bridge")
	feed := string(providers.post(t, "/iogrid.providers.v1.DashboardService/ListAuditEvents",
		"Authorization", "Bearer "+providers.value["IOGRID_SERVICE_TOKEN"], fmt.Sprintf(`{"providerId":{"value":%q}}`, provider)))
	if n := strings.Count(feed, "EVENT_KIND_ABUSE_FLAGGED"); n != 1 {
		t.Errorf("the block is in the feed %d times: %s", n, feed)
	}
	if l := letters(t, js); len(l) != 1 || l[0].Subject != "iogrid.deadletter.providers-svc-abuse-bridge" || l[0].Header.Get("Iogrid-Reason") != "provider_id is not a UUID" {
		t.Errorf("the letters are %v", l)
	}
	billing.start(t, "billing-svc")
	billing.ready(t)
	eventually(t, "the alarm", func() bool {
		alarms := billing.alarms(t)
		return len(alarms) == 1 && strings.HasPrefix(alarms[0], "providers-svc-abuse-bridge ")
	})
	// It goes back to the service that could not use it, and comes back from there.
	if out, err := billing.command(t, "replay", "test", "to see it come back", "1"); err != nil {
		t.Fatalf("replay: %q, %v", out, err)
	}
	done(t, js, "AUDIT", "providers-svc-abuse-bridge")
	if l := letters(t, js); len(l) != 1 || l[0].Sequence != 2 || string(l[0].Data) != `{"provider_id":"nobody"}` {
		t.Errorf("after the replay the letters are %v", l)
	}
	providers.stop(t)
	billing.stop(t)
}
