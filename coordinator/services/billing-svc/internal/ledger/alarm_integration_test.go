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

// Something that goes on opens the alarm that somebody closed, and is mailed again. What
// happened before he closed it does not.
func TestAnAlarmIsRaisedAgain(t *testing.T) {
	l, mail := fresh(t, wide), &inbox{}
	raise := func(text string, at time.Time) {
		t.Helper()
		if err := l.RaiseAgain(t.Context(), "x", "a day", text, at); err != nil {
			t.Fatal(err)
		}
		if err := l.mailAlarms(t.Context(), mail.send); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now().Add(-time.Hour)
	raise("the first", before)
	raise("the second", time.Now())
	if a := l.open(t); len(a) != 1 || a[0].Text != "the first" || len(mail.texts) != 1 {
		t.Fatalf("open: %+v, mails %q", a, mail.texts)
	}
	if err := l.CloseAlarm(t.Context(), l.open(t)[0].ID, who); err != nil {
		t.Fatal(err)
	}
	raise("the first, delivered once more", before)
	if a := l.open(t); len(a) != 0 || len(mail.texts) != 1 {
		t.Fatalf("open: %+v, mails %q", a, mail.texts)
	}
	raise("the third", time.Now().Add(time.Second))
	if a := l.open(t); len(a) != 1 || a[0].Text != "the third" || a[0].MailedAt == nil || len(mail.texts) != 2 {
		t.Fatalf("open: %+v, mails %q", a, mail.texts)
	}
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
	if err := l.mailAlarms(t.Context(), mail.send); !errors.Is(err, mail.fail) {
		t.Errorf("the mail failed and the answer is %v", err)
	}
	alarms := l.open(t)
	if len(alarms) != 2 || alarms[0].Reference != "b2" || alarms[0].MailedAt != nil || alarms[1].MailedAt != nil {
		t.Fatalf("open: %+v", alarms)
	}

	// The server is back: each is mailed once.
	mail.fail = nil
	l.minuteLater(t)
	for range 2 {
		if err := l.mailAlarms(t.Context(), mail.send); err != nil {
			t.Fatal(err)
		}
	}
	if all := strings.Join(mail.texts, ""); len(mail.texts) != 2 || !strings.Contains(all, "b1 has no answer") || !strings.Contains(all, "b2 has no answer") {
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

// minuteLater lets a minute pass for the mails.
func (l *Ledger) minuteLater(t *testing.T) {
	t.Helper()
	if _, err := l.pool.Exec(t.Context(), `UPDATE alarm SET mail_next_at = mail_next_at - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
}

func TestSeveralReplicasMailAnAlarmOnce(t *testing.T) {
	l := fresh(t, wide)
	names := []string{"b1", "b2", "b3"}
	for _, b := range names {
		if err := l.Raise(t.Context(), "x", b, "about "+b); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var all strings.Builder
	tenReplicas := func() {
		for _, err := range l.atOnce(t, 10, func(int) error {
			return l.mailAlarms(context.Background(), func(_ context.Context, _, text string) error {
				mu.Lock()
				defer mu.Unlock()
				all.WriteString(text)
				return nil
			})
		}) {
			refused(t, err, "", "")
		}
	}

	// All ten find the rows locked: whoever waited for them would mail them after another.
	tx, err := l.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM alarm FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	unlocked := make(chan error)
	go func() {
		time.Sleep(time.Second)
		unlocked <- tx.Rollback(context.Background())
	}()
	tenReplicas()
	if err := <-unlocked; err != nil {
		t.Fatal(err)
	}
	tenReplicas()
	for _, b := range names {
		if n := strings.Count(all.String(), "about "+b); n != 1 {
			t.Errorf("%d mails about %s, want 1", n, b)
		}
	}
}

// A server that takes each mail and says yes too late looks like one that is away.
func TestAMailWithoutAYesComesLessAndLess(t *testing.T) {
	l := fresh(t, wide)
	if err := l.Raise(t.Context(), "x", "b1", "about b1"); err != nil {
		t.Fatal(err)
	}
	var at []int
	for minute := range 130 {
		_ = l.mailAlarms(t.Context(), func(context.Context, string, string) error {
			at = append(at, minute)
			return errors.New("no answer in time")
		})
		l.minuteLater(t)
	}
	if want := []int{0, 1, 3, 7, 15, 31, 63, 123}; !slices.Equal(at, want) {
		t.Errorf("mailed in the minutes %v, want %v", at, want)
	}
}

func TestOneRefusedTextHoldsBackNoOther(t *testing.T) {
	l := fresh(t, wide)
	for _, text := range []string{"refused", "second", "third"} {
		if err := l.Raise(t.Context(), "x", text, text); err != nil {
			t.Fatal(err)
		}
	}
	mail := &inbox{}
	for range 4 {
		_ = l.mailAlarms(t.Context(), func(ctx context.Context, subject, text string) error {
			if strings.Contains(text, "refused") {
				return errors.New("554 not this text")
			}
			return mail.send(ctx, subject, text)
		})
		l.minuteLater(t)
	}
	if n := l.count(t, `alarm WHERE mailed_at IS NOT NULL`); len(mail.texts) != 2 || n != 2 {
		t.Errorf("%d alarms are mailed, want the 2 that the server takes: %q", n, mail.texts)
	}
}

func TestClosingDoesNotWaitForAMail(t *testing.T) {
	l := fresh(t, wide)
	if err := l.Raise(t.Context(), "x", "b1", "about b1"); err != nil {
		t.Fatal(err)
	}
	id := l.open(t)[0].ID
	if err := l.mailAlarms(t.Context(), func(ctx context.Context, _, _ string) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return l.CloseAlarm(ctx, id, who)
	}); err != nil {
		t.Errorf("closed while the mail is on its way: %v", err)
	}
	if alarms := l.open(t); len(alarms) != 0 {
		t.Errorf("open: %+v", alarms)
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
