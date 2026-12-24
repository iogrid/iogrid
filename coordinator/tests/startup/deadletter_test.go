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
	"github.com/nats-io/nats.go/jetstream"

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
	const mark = "someone@example.org"
	addr := freeAddr(t)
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
	addr := freeAddr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	full := jetstream.StreamConfig{Name: "DEADLETTERS", Subjects: []string{"iogrid.deadletter.>"}, MaxMsgSize: 4}
	if _, err := js.CreateStream(ctx, full); err != nil {
		t.Fatal(err)
	}
	c := open(t, addr, natsconn.Billing, natsconn.DeadLetters)
	seen := make(chan uint64, 1000)
	consumer := natsconn.Consumer{Name: "test", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Pause: 10 * time.Millisecond}
	go c.Consume(ctx, consumer, func(_ context.Context, m jetstream.Msg) error {
		meta, err := m.Metadata()
		if err != nil {
			return err
		}
		seen <- meta.NumDelivered
		return natsconn.Unusable{Reason: "the reason"}
	})
	eventually(t, "the event to be stored", func() bool { return c.Publish(ctx, "BILLING.metering.x", []byte("the event")) == nil })
	for n := uint64(0); n < 5; {
		select {
		case n = <-seen:
		case <-time.After(30 * time.Second):
			t.Fatalf("delivered %d times and no more", n)
		}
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
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s (%v)", path, resp.StatusCode, b, err)
	}
	return string(b)
}

// alarms returns the texts of the open alarms about dead letters.
func (r *run) alarms(t *testing.T) (texts []string) {
	t.Helper()
	var answer struct {
		Alarms []struct{ Kind, Reference, Text string }
	}
	if err := json.Unmarshal([]byte(r.get(t, "/v1/alarms")), &answer); err != nil {
		t.Fatal(err)
	}
	for _, a := range answer.Alarms {
		if a.Kind == "dead_letter" {
			texts = append(texts, a.Reference+": "+a.Text)
		}
	}
	slices.Sort(texts)
	return texts
}

func (r *run) exec(t *testing.T, sql string) {
	t.Helper()
	rows := r.query(t, sql)
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// Usage that billing-svc cannot store is put aside with an alarm, comes back when
// somebody plays it in, and counts once. Usage that it cannot store now waits.
func TestUsageThatCannotBeStored(t *testing.T) {
	const mark = "someone@example.org"
	w := newWorld(t)
	addr := freeAddr(t)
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
	count := func(workload string) (n int) {
		t.Helper()
		rows := billing.query(t, "SELECT count(*) FROM usage_event WHERE workload_id = $1", workload)
		for rows.Next() {
			if err := rows.Scan(&n); err != nil {
				t.Fatal(err)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A rule that the database gets for the test, so that it can be taken away again.
	billing.exec(t, "ALTER TABLE usage_event ADD CONSTRAINT no_gpu CHECK (workload_type <> 'GPU')")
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

	list, err := billing.command(t)
	if lines := strings.Split(strings.TrimSpace(list), "\n"); err != nil || len(lines) != 4 ||
		!strings.HasPrefix(lines[3], "4  ") || !strings.HasSuffix(lines[3], reasons[3]) || strings.Contains(list, mark) {
		t.Errorf("the list is (%v)\n%s", err, list)
	}
	if out, err := billing.command(t, "show", "2"); err != nil || out != bad[1]+"\n" {
		t.Errorf("show: %q, %v", out, err)
	}
	for _, args := range [][]string{{"replay"}, {"away", "4"}, {"replay", "x"}, {"replay", "99"}, {"show", "-1"}} {
		if out, err := billing.command(t, args...); err == nil {
			t.Errorf("%q: %q and no error", args, out)
		}
	}

	// Too early, it is a new letter. After the repair it is stored, and a second time
	// it counts no more.
	again := func(number string) {
		t.Helper()
		if out, err := billing.command(t, "replay", number); err != nil || out != "" {
			t.Fatalf("replay %s: %q, %v\n%s", number, out, err, &billing.out)
		}
		done(t, js, "BILLING", "billing-svc-metering")
	}
	event := bad[3]
	again("4")
	if l := letters(t, js); len(l) != 4 || l[3].Sequence != 5 || string(l[3].Data) != event {
		t.Fatalf("after a replay that was too early: %v", l)
	}
	billing.exec(t, "ALTER TABLE usage_event DROP CONSTRAINT no_gpu")
	again("5")
	if n, l := count(refused), letters(t, js); n != 1 || len(l) != 3 {
		t.Errorf("after the replay the usage is there %d times, with %d letters", n, len(l))
	}
	send(event)
	done(t, js, "BILLING", "billing-svc-metering")
	if n, l := count(refused), letters(t, js); n != 1 || len(l) != 3 {
		t.Errorf("sent once more, the usage is there %d times, with %d letters", n, len(l))
	}

	// The table is away for a while, as before a migration.
	billing.exec(t, "ALTER TABLE usage_event RENAME TO usage_event_away")
	send(usage(waits, "DOCKER"))
	eventually(t, "a second try", func() bool {
		c, err := js.Consumer(ctx, "BILLING", "billing-svc-metering")
		return err == nil && c.CachedInfo().NumRedelivered == 1
	})
	billing.exec(t, "ALTER TABLE usage_event_away RENAME TO usage_event")
	eventually(t, "the usage to be stored", func() bool { return count(waits) == 1 })
	if l := letters(t, js); len(l) != 3 {
		t.Errorf("%d letters: a reason that passes made one", len(l))
	}
	billing.stop(t)
	billing.marks["a value of an event"] = mark
	billing.silent(t)
}

// A block comes twice into the feed of a provider when the stream delivers it twice, unless
// it is known. One that nobody can read is put aside, and billing-svc raises the alarm.
func TestBlockThatCannotBeShown(t *testing.T) {
	w := newWorld(t)
	addr := freeAddr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()
	providers, billing := find(t, w, "providers-svc", "letters", addr), find(t, w, "billing-svc", "alarms", addr)
	providers.start(t, "providers-svc")
	providers.ready(t)
	streamConfig(t, js, "AUDIT")
	provider := uuid.NewString()
	block := fmt.Sprintf(`{"timestamp":"2026-12-25T00:00:00Z","provider_id":%q,"event_kind":"abuse_flagged","destination":"example.com:443"}`, provider)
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
	providers.stop(t)
	billing.stop(t)
}
