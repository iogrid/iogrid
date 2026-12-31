//go:build integration

package ledger

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// identity stands in for identity-svc: it makes one mail of one name, or answers something else.
type identity struct {
	mu    sync.Mutex
	mails []news.Event
	says  string // instead of taking it
	fail  error  // it has taken it, and the answer is lost
}

func (i *identity) tell(_ context.Context, e news.Event) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.says != "" {
		return i.says, nil
	}
	for _, m := range i.mails {
		if m.Name == e.Name {
			return news.Known, i.fail
		}
	}
	i.mails = append(i.mails, e)
	return news.Taken, i.fail
}

// has compares how many alarms each mail tells of.
func (i *identity) has(t *testing.T, what string, want ...int) {
	t.Helper()
	got := []int{}
	for _, m := range i.mails {
		if m.Kind != news.Alarm || m.User != uuid.Nil || m.Workspace != uuid.Nil || m.About == "" || time.Since(m.At) > time.Minute {
			t.Errorf("%s: identity-svc does not take %+v", what, m)
		}
		got = append(got, m.Facts.Alarms)
	}
	if !slices.Equal(got, append([]int{}, want...)) {
		t.Errorf("%s: the mails tell of %v alarms, want %v", what, got, want)
	}
}

func (l *Ledger) tells(t *testing.T, to *identity) {
	t.Helper()
	if err := l.tellAlarms(t.Context(), to.tell); err != nil {
		t.Fatal(err)
	}
}

func (l *Ledger) open(t *testing.T) []Alarm {
	t.Helper()
	alarms, err := l.OpenAlarms(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return alarms
}

// Something that goes on opens the alarm that somebody closed, and is mailed again. What
// happened before he closed it does not.
func TestAnAlarmIsRaisedAgain(t *testing.T) {
	l, mail := fresh(t, wide), &identity{}
	raise := func(text string, at time.Time) {
		t.Helper()
		if err := l.RaiseAgain(t.Context(), "x", "a day", text, at); err != nil {
			t.Fatal(err)
		}
		l.tells(t, mail)
	}
	before := time.Now().Add(-time.Hour)
	raise("the first", before)
	raise("the second", time.Now())
	if a := l.open(t); len(a) != 1 || a[0].Text != "the first" {
		t.Fatalf("open: %+v", a)
	}
	mail.has(t, "the first", 1)
	if err := l.CloseAlarm(t.Context(), l.open(t)[0].ID, who); err != nil {
		t.Fatal(err)
	}
	raise("the first, delivered once more", before)
	if a := l.open(t); len(a) != 0 {
		t.Fatalf("open: %+v", a)
	}
	mail.has(t, "what was before", 1)
	raise("the third", time.Now().Add(time.Second))
	if a := l.open(t); len(a) != 1 || a[0].Text != "the third" || a[0].MailedAt == nil {
		t.Fatalf("open: %+v", a)
	}
	mail.has(t, "the third", 1, 1)
}

func TestAnAlarmStaysUntilItIsClosed(t *testing.T) {
	l := fresh(t, wide)
	for range 3 {
		if err := l.Raise(t.Context(), "build_not_closed", "b1", "Build b1 has no answer."); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Raise(t.Context(), "build_not_closed", "b2", "Build b2 has no answer."); err != nil {
		t.Fatal(err)
	}

	// While no such mail can leave, both stand there and say that nobody was told. That is no error.
	mail := &identity{}
	var alarms []Alarm
	for _, mail.says = range []string{news.Waits, news.Nobody, news.Enough, news.Waits} {
		l.tells(t, mail)
		if alarms = l.open(t); len(alarms) != 2 || alarms[0].Reference != "b2" || alarms[0].MailedAt != nil || alarms[1].MailedAt != nil {
			t.Fatalf("%s: open: %+v", mail.says, alarms)
		}
	}

	// Now it takes them: both together, in one mail.
	mail.says = ""
	for range 2 {
		l.tells(t, mail)
	}
	mail.has(t, "it takes them", 2)
	if alarms = l.open(t); len(alarms) != 2 || alarms[0].MailedAt == nil || alarms[1].MailedAt == nil {
		t.Errorf("a mail does not close an alarm: %+v", alarms)
	}

	for _, by := range []string{who, "somebody later"} {
		if err := l.CloseAlarm(t.Context(), alarms[0].ID, by); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.count(t, `alarm WHERE id = $1 AND closed_by = $2`, alarms[0].ID, who); n != 1 {
		t.Error("it does not say who closed it first")
	}
	refused(t, l.CloseAlarm(t.Context(), 1<<40, who), UnknownAlarm, "")
	if err := l.Raise(t.Context(), "build_not_closed", "b2", "Build b2 has no answer."); err != nil {
		t.Fatal(err)
	}
	if alarms = l.open(t); len(alarms) != 1 || alarms[0].Reference != "b1" {
		t.Errorf("open after closing b2: %+v", alarms)
	}
}

func TestSeveralReplicasTellOfAnAlarmOnce(t *testing.T) {
	l, mail := fresh(t, wide), &identity{fail: errors.New("the answer is lost")}
	raise := func(name string) {
		t.Helper()
		if err := l.Raise(t.Context(), "x", name, "about "+name); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"b1", "b2", "b3"} {
		raise(name)
	}
	// Nobody knows that the mail is on its way, so they are told again, with the same name.
	for _, fail := range []error{mail.fail, nil} {
		mail.fail = fail
		for _, err := range l.atOnce(t, 10, func(int) error { return l.tellAlarms(context.Background(), mail.tell) }) {
			if !errors.Is(err, fail) {
				t.Error(err)
			}
		}
	}
	mail.has(t, "ten replicas", 3)
	raise("b4")
	l.tells(t, mail)
	mail.has(t, "the next one", 3, 1)
}

// Whoever closes an alarm does not wait for a mail about it, and what is raised again meanwhile is a new one.
func TestAnAlarmIsClosedWhileItIsTold(t *testing.T) {
	l, mail := fresh(t, wide), &identity{}
	if err := l.Raise(t.Context(), "x", "b1", "about b1"); err != nil {
		t.Fatal(err)
	}
	id := l.open(t)[0].ID
	if err := l.tellAlarms(t.Context(), func(ctx context.Context, e news.Event) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := l.CloseAlarm(ctx, id, who); err != nil {
			t.Errorf("closed while the mail is on its way: %v", err)
		}
		if err := l.RaiseAgain(ctx, "x", "b1", "once more", time.Now().Add(time.Second)); err != nil {
			t.Error(err)
		}
		return mail.tell(ctx, e)
	}); err != nil {
		t.Fatal(err)
	}
	if a := l.open(t); len(a) != 1 || a[0].MailedAt != nil {
		t.Errorf("open: %+v", a)
	}
	l.tells(t, mail)
	mail.has(t, "once more", 1, 1)
}

func TestLookAtHolds(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	old, young, ended := l.reserved(t, ws, 10), l.reserved(t, ws, 10), l.reserved(t, ws, 10)
	if _, err := l.Close(t.Context(), ended, ws, nil); err != nil {
		t.Fatal(err)
	}
	refusedLong, refusedNow := order(ws, 1000), order(ws, 1000)
	for _, o := range []Order{refusedLong, refusedNow} {
		_, err := l.Reserve(t.Context(), o)
		refused(t, err, InsufficientCredit, "")
	}
	for id, age := range map[string]string{old: "73 hours", young: "71 hours", ended: "100 hours", refusedLong.BuildID: "25 hours", refusedNow.BuildID: "23 hours"} {
		if _, err := l.pool.Exec(t.Context(), `
			UPDATE credit_hold SET created_at = now() - $2::interval, closed_at = CASE WHEN closed_at IS NOT NULL THEN now() - $2::interval END
			 WHERE build_id = $1`, id, age); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := l.lookAtHolds(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if alarms := l.open(t); len(alarms) != 1 || alarms[0].Kind != "old_hold" || alarms[0].Reference != old ||
		!strings.Contains(alarms[0].Text, ws.String()) {
		t.Errorf("alarms: %+v", alarms)
	}
	for id, want := range map[string]int{old: 1, young: 1, ended: 1, refusedNow.BuildID: 1, refusedLong.BuildID: 0} {
		if n := l.count(t, `credit_hold WHERE build_id = $1`, id); n != want {
			t.Errorf("%d rows of hold %s, want %d", n, id, want)
		}
	}
}
