//go:build integration

package ledger

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// inbox takes the mails of the operators, or fails.
type inbox struct {
	texts []string
	fail  error
}

func (i *inbox) send(_ context.Context, _, text string) error {
	if i.fail != nil {
		return i.fail
	}
	i.texts = append(i.texts, text)
	return nil
}

func (l *Ledger) open(t *testing.T) []Alarm {
	t.Helper()
	alarms, err := l.OpenAlarms(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return alarms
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

	// While no mail can be sent, both stand there and say that nobody was told.
	mail := &inbox{fail: errors.New("the mail server is away")}
	for range 2 {
		if err := l.mailAlarms(t.Context(), mail.send); !errors.Is(err, mail.fail) {
			t.Errorf("the mail failed and the answer is %v", err)
		}
	}
	alarms := l.open(t)
	if len(alarms) != 2 || alarms[0].Reference != "b2" || alarms[0].MailedAt != nil || alarms[1].MailedAt != nil {
		t.Fatalf("open: %+v", alarms)
	}

	// The server is back: one mail with both, and no second one.
	mail.fail = nil
	for range 2 {
		if err := l.mailAlarms(t.Context(), mail.send); err != nil {
			t.Fatal(err)
		}
	}
	if len(mail.texts) != 1 || !strings.Contains(mail.texts[0], "b1 has no answer") || !strings.Contains(mail.texts[0], "b2 has no answer") {
		t.Errorf("mails: %q", mail.texts)
	}
	if alarms = l.open(t); len(alarms) != 2 || alarms[0].MailedAt == nil {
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

func TestSeveralReplicasMailAnAlarmOnce(t *testing.T) {
	l := fresh(t, wide)
	for _, b := range []string{"b1", "b2", "b3"} {
		if err := l.Raise(t.Context(), "x", b, "about "+b); err != nil {
			t.Fatal(err)
		}
	}
	var mails atomic.Int64
	for _, err := range l.atOnce(t, 10, func(int) error {
		return l.mailAlarms(context.Background(), func(context.Context, string, string) error {
			mails.Add(1)
			time.Sleep(200 * time.Millisecond)
			return nil
		})
	}) {
		refused(t, err, "", "")
	}
	if n := mails.Load(); n != 1 {
		t.Errorf("%d mails, want 1", n)
	}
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
