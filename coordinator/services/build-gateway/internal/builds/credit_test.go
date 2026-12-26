package builds_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// The credit of a build (ADR 0004, section 4). What each end costs is in TestWhoPays. With the
// integration tag these run on PostgreSQL too, and every call of gateway() is a pod that
// remembers nothing.

func minutesOf(req builds.SubmitRequest, secs int) builds.SubmitRequest {
	req.TimeoutSecs = secs
	return req
}

func refusal(t *testing.T, err error) *credit.Refusal {
	t.Helper()
	var no *credit.Refusal
	if !errors.As(err, &no) {
		t.Fatalf("not refused: %v", err)
	}
	return no
}

// The whole way: 10 minutes are reserved, 7 are charged and 3 come back.
func TestCredit_ReservedChargedAndGivenBack(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 10*credit.Grid)
	req := minutesOf(validSubmit(), 600)
	req.APIKey = "key-1"
	b := e.submitted(t, req)
	if b.Status != builds.StatusDispatched || !b.Hold.Open || b.Hold.Reserved != 5*credit.Grid || b.Hold.ReservedMinutes != 10 || b.Hold.Price != credit.Grid/2 {
		t.Fatalf("after the order: %s %+v", b.Status, b.Hold)
	}
	if h := e.credit.Hold(b.ID); h.APIKey != "key-1" || h.WorkspaceID != "ws-1" || h.Platform != builds.PlatformIOS || e.credit.Available("ws-1") != 5*credit.Grid {
		t.Fatalf("reserved %+v, left %s", h, e.credit.Available("ws-1"))
	}
	if _, err := e.gateway().Job(bg, b.ID); err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.clock.Advance(6*time.Minute + time.Second)
	e.report(t, b.ID, builds.StatusSucceeded, 0)
	e.wantCharged(t, b.ID, 7)
	if left := e.credit.Available("ws-1"); left != 6*credit.Grid+credit.Grid/2 {
		t.Fatalf("left: %s", left)
	}
	if b := e.stored(t, b.ID); b.Hold.End != builds.EndCharged || b.Hold.Reserved != 5*credit.Grid {
		t.Fatalf("at the end: %+v", b.Hold)
	}
}

// The credit is that of its platform, and a build without timeout_secs reserves what it has
// then.
func TestCredit_WhatIsReserved(t *testing.T) {
	e := newRestartEnv(t)
	e.android = true
	droid := builds.SubmitRequest{Platform: builds.PlatformAndroid, Source: builds.SourceUpload, BuildCommand: "make"}
	for name, c := range map[string]struct {
		req      builds.SubmitRequest
		platform string
		minutes  int
		status   builds.Status
	}{
		"nothing said":       {validSubmit(), "ios", builds.DefaultTimeoutSecs / 60, builds.StatusDispatched},
		"a started minute":   {minutesOf(validSubmit(), 61), "ios", 2, builds.StatusDispatched},
		"waits for a source": {minutesOf(uploadRequest(), 60), "ios", 1, builds.StatusAwaitingSource},
		"for Android":        {minutesOf(droid, 120), "android", 2, builds.StatusAwaitingSource},
	} {
		b, err := e.submit2("ws-"+strings.ReplaceAll(name, " ", "-"), c.req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h := e.credit.Hold(b.ID); b.Status != c.status || h.Platform != c.platform || h.ReservedMinutes != c.minutes || b.Hold.Hold != h.Hold {
			t.Errorf("%s: %s, %+v, the build says %+v", name, b.Status, h, b.Hold)
		}
	}
}

// Every "no" of billing-svc: the customer gets it, nothing is left of the build, and the same
// order with the same key is a new one.
func TestCredit_Refused(t *testing.T) {
	for _, no := range []*credit.Refusal{
		{Code: credit.Insufficient, Needed: 5 * credit.Grid, Available: credit.Grid},
		{Code: credit.Frozen},
		{Code: credit.DailyLimit},
		{Code: credit.TryLater, Reason: "credit", RetryAfter: time.Minute},
	} {
		t.Run(no.Code, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Refuse("ws-1", no)
			req := minutesOf(keyed("k-1"), 600)
			_, err := e.submit2("ws-1", req)
			if got := refusal(t, err); *got != *no {
				t.Fatalf("got %+v, want %+v", got, no)
			}
			all, err := e.store.List(bg, "ws-1", "", 10)
			if err != nil || len(all) != 0 || len(e.disp.Submissions()) != 0 {
				t.Fatalf("left: %+v, %v, %d submissions", all, err, len(e.disp.Submissions()))
			}
			e.credit.Refuse("ws-1", nil)
			b, err := e.submit2("ws-1", req)
			if err != nil || b.Status != builds.StatusDispatched || len(e.credit.Builds()) != 2 {
				t.Fatalf("the same order with credit: %+v, %v, holds %v", b, err, e.credit.Builds())
			}
		})
	}
}

// While nobody knows whether there is credit, the build waits: nobody hands it out, and the
// same order goes on with the same build and the same hold.
func TestCredit_NoAnswer(t *testing.T) {
	lost := errors.New("connection reset")
	for name, answered := range map[string]bool{"the request was lost": false, "the answer was lost": true} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 10*credit.Grid)
			e.credit.Lose(func(step, _ string, done bool) error {
				if step == credittest.Reserve && done == answered {
					return lost
				}
				return nil
			})
			order := minutesOf(keyed("k-1"), 600)
			if _, err := e.submit2("ws-1", order); !errors.Is(err, builds.ErrBillingUnavailable) {
				t.Fatalf("got %v", err)
			}
			waiting, err := e.store.List(bg, "ws-1", "", 10)
			if err != nil || len(waiting) != 1 || waiting[0].Status != builds.StatusAwaitingCredit {
				t.Fatalf("stored: %+v, %v", waiting, err)
			}
			id := waiting[0].ID
			// It is no build that waits for a Mac.
			e.clock.Advance(5 * time.Minute)
			if b := e.reconcile(t, id); b.Status != builds.StatusAwaitingCredit || len(e.disp.Submissions()) != 0 {
				t.Fatalf("after a round: %s, %d submissions", b.Status, len(e.disp.Submissions()))
			}
			if _, err := e.gateway().Job(bg, id); !errors.Is(err, builds.ErrInvalidTransition) {
				t.Fatalf("handed out without credit: %v", err)
			}
			// Asked again, and still nobody there: it counts from here.
			if _, err := e.submit2("ws-1", order); !errors.Is(err, builds.ErrBillingUnavailable) {
				t.Fatalf("got %v", err)
			}
			e.clock.Advance(6 * time.Minute)
			if b := e.reconcile(t, id); b.Status != builds.StatusAwaitingCredit {
				t.Fatalf("6 minutes after it was sent again: %s", b.Status)
			}
			e.credit.Away(false)
			b, err := e.submit2("ws-1", order)
			if err != nil || b.ID != id || b.Status != builds.StatusDispatched || len(e.disp.Submissions()) != 1 {
				t.Fatalf("the same order: %+v, %v", b, err)
			}
			if h := e.credit.Hold(id); h.Changes != 1 || len(e.credit.Builds()) != 1 || e.credit.Available("ws-1") != 5*credit.Grid {
				t.Fatalf("reserved %+v, left %s", h, e.credit.Available("ws-1"))
			}
		})
	}
}

// build-gateway stopped after it stored the build, or before it stored the answer, and nobody
// sends the order again: after 10 minutes the build ends free and its key can be used.
func TestCredit_NobodyAsksAgain(t *testing.T) {
	for name, answered := range map[string]bool{"nothing reserved": false, "reserved": true} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 10*credit.Grid)
			e.credit.Lose(func(_, _ string, done bool) error {
				if done == answered {
					return errors.New("the pod was stopped")
				}
				return nil
			})
			order := minutesOf(keyed("k-1"), 600)
			if _, err := e.submit2("ws-1", order); !errors.Is(err, builds.ErrBillingUnavailable) {
				t.Fatal(err)
			}
			e.credit.Away(false)
			open, err := e.store.List(bg, "ws-1", "", 10)
			if err != nil || len(open) != 1 {
				t.Fatalf("%+v, %v", open, err)
			}
			id := open[0].ID
			e.clock.Advance(10*time.Minute - time.Second)
			if b := e.reconcile(t, id); b.Status != builds.StatusAwaitingCredit {
				t.Fatalf("before the 10 minutes: %s", b.Status)
			}
			e.clock.Advance(time.Second)
			b := e.reconcile(t, id)
			if b.Status != builds.StatusRejected || b.Failure != builds.FailureMachine || !strings.Contains(b.ResultsNote+b.StatusNote, "order it again") {
				t.Fatalf("after the 10 minutes: %+v", b)
			}
			if h := e.credit.Hold(id); h.Open || h.Charged != 0 || e.credit.Available("ws-1") != 10*credit.Grid || e.stored(t, id).Hold.Open {
				t.Fatalf("still reserved: %+v, left %s", h, e.credit.Available("ws-1"))
			}
			// The first request arrives only now: it gets no credit any more.
			if _, err := e.credit.Reserve(bg, credit.Order{BuildID: id, WorkspaceID: "ws-1", TimeoutSecs: 600}); err == nil {
				t.Fatal("a late request still reserves")
			}
			if again, err := e.submit2("ws-1", order); err != nil || again.ID == id || again.Status != builds.StatusDispatched {
				t.Fatalf("its key is not free: %+v, %v", again, err)
			}
		})
	}
}

// An order without a key cannot be sent again, so nobody waits for it.
func TestCredit_NoAnswerWithoutAKey(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 10*credit.Grid)
	e.credit.Lose(func(_, _ string, done bool) error {
		if done {
			return errors.New("connection reset")
		}
		return nil
	})
	if _, err := e.submit2("ws-1", minutesOf(validSubmit(), 600)); !errors.Is(err, builds.ErrBillingUnavailable) {
		t.Fatal(err)
	}
	e.credit.Away(false)
	id := e.credit.Builds()[0]
	if b := e.stored(t, id); b.Status != builds.StatusRejected || b.Hold.End != builds.EndFree {
		t.Fatalf("%s %+v", b.Status, b.Hold)
	}
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	e.wantCharged(t, id, 0)
	if left := e.credit.Available("ws-1"); left != 10*credit.Grid {
		t.Fatalf("left: %s", left)
	}
}

// The build was ended while the reservation was on its way: it gets no credit, and nobody
// hands it out.
func TestCredit_ReservedTooLate(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 10*credit.Grid)
	once := true
	e.credit.Lose(func(step, id string, done bool) error {
		if step == credittest.Reserve && !done && once {
			once = false
			if _, err := e.gateway().Cancel(bg, "ws-1", id, ""); err != nil {
				t.Error(err)
			}
		}
		return nil
	})
	b, err := e.submit2("ws-1", minutesOf(keyed("k-1"), 600))
	if err != nil || b.Status != builds.StatusCancelled || len(e.disp.Submissions()) != 0 {
		t.Fatalf("%+v, %v", b, err)
	}
	if h := e.credit.Hold(b.ID); h.Open || h.Changes != 0 || e.credit.Available("ws-1") != 10*credit.Grid {
		t.Fatalf("%+v, left %s", h, e.credit.Available("ws-1"))
	}
	if b := e.reconcile(t, b.ID); b.Status != builds.StatusCancelled || b.Hold.Open {
		t.Fatalf("later: %s %+v", b.Status, b.Hold)
	}
}

// It was cancelled after its credit was reserved and before that was stored.
func TestCredit_CancelledWhileItIsReserved(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 10*credit.Grid)
	once := true
	e.credit.Lose(func(step, id string, done bool) error {
		if step == credittest.Reserve && done && once {
			once = false
			if _, err := e.gateway().Cancel(bg, "ws-1", id, ""); err != nil {
				t.Error(err)
			}
		}
		return nil
	})
	b, err := e.submit2("ws-1", minutesOf(keyed("k-1"), 600))
	if err != nil || b.Status != builds.StatusCancelled || len(e.disp.Submissions()) != 0 {
		t.Fatalf("%+v, %v", b, err)
	}
	e.wantCharged(t, b.ID, 0)
	if left := e.credit.Available("ws-1"); left != 10*credit.Grid {
		t.Fatalf("left: %s", left)
	}
}

// The same order was sent again, and the second request was faster than the answer to the first.
func TestCredit_OnlyTheFirstAnswerCounts(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 10*credit.Grid)
	order, once := minutesOf(keyed("k-1"), 600), true
	e.credit.Lose(func(step, _ string, done bool) error {
		if step == credittest.Reserve && done && once {
			once = false
			e.disp.FailNextSubmit(errors.New("connection refused"))
			if b, err := e.submit2("ws-1", order); err != nil || b.Status != builds.StatusQueued {
				t.Errorf("the second request: %+v, %v", b, err)
			}
		}
		return nil
	})
	b, err := e.submit2("ws-1", order)
	if err != nil || b.Status != builds.StatusQueued || len(e.disp.Submissions()) != 0 {
		t.Fatalf("handed over by both: %+v, %v", b, err)
	}
	if h := e.credit.Hold(b.ID); h.Changes != 1 || e.credit.Available("ws-1") != 5*credit.Grid {
		t.Fatalf("%+v, left %s", h, e.credit.Available("ws-1"))
	}
}

// Before each hand-over billing-svc is asked whether the credit is still good.
func TestCredit_NotGoodAnyMore(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(e *restartEnv, id string)
		says string
	}{
		"frozen":              {func(e *restartEnv, _ string) { e.credit.Freeze("ws-1", true) }, "frozen"},
		"the key was revoked": {func(e *restartEnv, _ string) { e.credit.Revoke("key-1") }, "revoked"},
		"an operator gave it back": {func(e *restartEnv, id string) {
			if _, err := e.credit.Close(bg, id, "ws-1", nil); err != nil {
				panic(err)
			}
		}, "no longer reserved"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 100*credit.Grid)
			req := validSubmit()
			req.APIKey = "key-1"
			b := e.submitted(t, req)
			if _, err := e.gateway().Job(bg, b.ID); err != nil {
				t.Fatal(err)
			}
			c.do(e, b.ID)
			// It is asked for twice: the first answer can get lost.
			for range 2 {
				if job, err := e.gateway().Job(bg, b.ID); !errors.Is(err, builds.ErrInvalidTransition) || job != nil {
					t.Fatalf("handed out: %+v, %v", job, err)
				}
			}
			got := e.stored(t, b.ID)
			if got.Status != builds.StatusRejected || got.Failure != builds.FailureRefused || !strings.Contains(got.StatusNote+got.ResultsNote, c.says) {
				t.Fatalf("%s, %s, %q", got.Status, got.Failure, got.StatusNote+got.ResultsNote)
			}
			if h := e.credit.Hold(b.ID); h.Open || h.Charged != 0 || h.Changes != 2 {
				// One that an operator closed has changed twice as well.
				t.Fatalf("%+v", h)
			}
			if got.Hold.Open || got.Hold.End != builds.EndNotGood || got.SettleDue != nil || len(e.meter.Events()) != 0 {
				t.Fatalf("%+v, due %v, counted %v", got.Hold, got.SettleDue, e.meter.Events())
			}
			if left := e.credit.Available("ws-1"); left != 100*credit.Grid {
				t.Fatalf("left: %s", left)
			}
			if c := e.disp.Cancels(); !slices.Contains(c, b.ID) {
				t.Fatalf("workloads-svc still has it, told of %v", c)
			}
		})
	}
}

// A build that runs goes on and is charged, whatever happens to its workspace and key.
func TestCredit_FrozenWhileItRuns(t *testing.T) {
	e := newRestartEnv(t)
	req := validSubmit()
	req.APIKey = "key-1"
	b := e.submitted(t, req)
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.credit.Freeze("ws-1", true)
	e.credit.Revoke("key-1")
	// An attempt that is delivered again asks for the job of the same build.
	if _, err := e.gateway().Job(bg, b.ID); err != nil {
		t.Fatalf("stopped: %v", err)
	}
	e.clock.Advance(3 * time.Minute)
	e.report(t, b.ID, builds.StatusSucceeded, 0)
	e.wantCharged(t, b.ID, 3)
}

// The first Mac gave the build back, so the second one is asked about again.
func TestCredit_FrozenBeforeTheSecondMac(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.clock.Advance(5 * time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{Status: "queued", GivenBack: 1})
	if got := e.reconcile(t, b.ID); got.StartedAt != nil {
		t.Fatalf("not given back: %+v", got)
	}
	e.credit.Freeze("ws-1", true)
	if _, err := e.gateway().Job(bg, b.ID); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("handed out: %v", err)
	}
	e.wantCharged(t, b.ID, 0)
}

// billing-svc is away at each step: nothing is accepted or handed out, what runs goes on, and
// the charge is asked for until it is there.
func TestCredit_BillingAway(t *testing.T) {
	e := newRestartEnv(t)
	waits, runs := e.submit(t), e.submit(t)
	e.report(t, runs.ID, builds.StatusRunning, 0)
	e.credit.Away(true)
	if _, err := e.submit2("ws-1", validSubmit()); !errors.Is(err, builds.ErrBillingUnavailable) {
		t.Fatalf("accepted: %v", err)
	}
	if _, err := e.gateway().Job(bg, waits.ID); !errors.Is(err, builds.ErrBillingUnavailable) {
		t.Fatalf("handed out: %v", err)
	}
	if b := e.stored(t, waits.ID); b.Status != builds.StatusDispatched {
		t.Fatalf("the waiting one: %s", b.Status)
	}
	e.clock.Advance(4 * time.Minute)
	if b := e.report(t, runs.ID, builds.StatusSucceeded, 0); b.Status != builds.StatusSucceeded {
		t.Fatalf("the running one: %s", b.Status)
	}
	before := e.credit.Calls(credittest.Close)
	for range 5 {
		e.clock.Advance(time.Minute)
		if b := e.reconcile(t, runs.ID); b.SettleDue == nil || !b.Hold.Open {
			t.Fatalf("settled without an answer: %+v", b.Hold)
		}
	}
	if n := e.credit.Calls(credittest.Close) - before; n < 4 {
		t.Fatalf("asked %d times in 5 minutes", n)
	}
	e.credit.Away(false)
	e.clock.Advance(time.Minute)
	e.reconcile(t, runs.ID)
	e.wantCharged(t, runs.ID, 4)
	if _, err := e.gateway().Job(bg, waits.ID); err != nil {
		t.Fatalf("the waiting one is not handed out any more: %v", err)
	}
}

// An hour after its end somebody has to look, once, and it is still closed later.
func TestCredit_NotClosedForAnHour(t *testing.T) {
	for name, free := range map[string]bool{"charged": false, "free": true} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			b := e.submit(t)
			e.credit.Lose(func(step, _ string, _ bool) error {
				if step == credittest.Close {
					return errors.New("connection refused")
				}
				return nil
			})
			want := 0
			if free {
				e.cancelled(t, b.ID)
			} else {
				want = 2
				e.report(t, b.ID, builds.StatusRunning, 0)
				e.clock.Advance(2 * time.Minute)
				e.report(t, b.ID, builds.StatusFailed, 65)
			}
			e.clock.Advance(59 * time.Minute)
			e.reconcile(t, b.ID)
			if a := e.credit.Alarms(); len(a) != 0 {
				t.Fatalf("too early: %v", a)
			}
			for range 3 {
				e.clock.Advance(time.Minute)
				e.reconcile(t, b.ID)
			}
			if a := e.credit.Alarms(); !slices.Equal(a, []string{"build_not_closed " + b.ID}) {
				t.Fatalf("alarms: %v", a)
			}
			e.credit.Away(false)
			e.clock.Advance(time.Minute)
			e.reconcile(t, b.ID)
			e.wantCharged(t, b.ID, want)
		})
	}
}

// What billing-svc refuses at the end is final. It has told a person, so nobody asks again.
func TestCredit_CloseRefused(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	e.report(t, b.ID, builds.StatusRunning, 0)
	// An operator gave the credit back while it ran.
	if _, err := e.credit.Close(bg, b.ID, "ws-1", nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	e.report(t, b.ID, builds.StatusSucceeded, 0)
	n := e.credit.Calls(credittest.Close)
	e.clock.Advance(2 * time.Minute)
	got := e.reconcile(t, b.ID)
	if got.Status != builds.StatusSucceeded || got.Hold.Open || got.SettleDue != nil || got.Hold.Charged != 0 || e.credit.Calls(credittest.Close) != n {
		t.Fatalf("%s %+v, due %v, asked %d times more", got.Status, got.Hold, got.SettleDue, e.credit.Calls(credittest.Close)-n)
	}
	if a := e.credit.Alarms(); !slices.Equal(a, []string{"close_with_other_numbers " + b.ID}) {
		t.Fatalf("alarms: %v", a)
	}
}

// Our object store was full or away: the customer does not pay for that. It is this service
// that knows it, not the Mac.
func TestCredit_OurStoreFailed(t *testing.T) {
	for name, st := range map[string]builds.Status{"it fails for that": builds.StatusFailed, "it succeeds all the same": builds.StatusSucceeded} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			req := validSubmit()
			req.ArtifactPaths = []string{"a.txt"}
			b := e.submitted(t, req)
			e.report(t, b.ID, builds.StatusRunning, 0)
			e.files.Fail(errors.New("no space left"))
			if err := e.result(b.ID, "a.txt", "content", 0); err == nil {
				t.Fatal("stored")
			}
			e.files.Fail(nil)
			e.clock.Advance(3 * time.Minute)
			code := int32(-1)
			if st == builds.StatusSucceeded {
				if err := e.result(b.ID, "a.txt", "content", 0); err != nil {
					t.Fatal(err)
				}
				code = 0
			}
			e.report(t, b.ID, st, code)
			if st == builds.StatusFailed {
				e.wantCharged(t, b.ID, 0)
				if note := e.stored(t, b.ID).ResultsNote; note == "" {
					t.Fatal("nobody says why it is free")
				}
				return
			}
			e.wantCharged(t, b.ID, 3)
		})
	}
}

// A build from before orders took credit ends without a charge, and nobody asks about it.
func TestCredit_BuildFromBefore(t *testing.T) {
	e := newRestartEnv(t)
	old := &builds.Build{
		ID: queuedID, WorkspaceID: "ws-1", SubmittedByUserID: "u-1", Status: builds.StatusQueued,
		GitURL: "https://github.com/example/app.git", GitRef: "main", XcodeVersion: "16.2", BuildCommand: "make", SubmittedAt: e.clock.Now(),
	}
	if err := e.store.Create(bg, old, 1); err != nil {
		t.Fatal(err)
	}
	e.credit.Away(true)
	if _, err := e.gateway().Job(bg, queuedID); err != nil {
		t.Fatalf("not handed out: %v", err)
	}
	e.report(t, queuedID, builds.StatusRunning, 0)
	e.clock.Advance(5 * time.Minute)
	b := e.report(t, queuedID, builds.StatusSucceeded, 0)
	if b = e.reconcile(t, b.ID); b.Hold != nil || b.SettleDue != nil || len(e.credit.Builds()) != 0 || e.credit.Calls(credittest.Close) != 0 {
		t.Fatalf("%+v, due %v, holds %v", b.Hold, b.SettleDue, e.credit.Builds())
	}
	// Its minutes are still counted.
	if ev := e.meter.Events(); len(ev) != 1 || ev[0].BillableMinutes != 5 {
		t.Fatalf("counted: %+v", ev)
	}
}

// A pod of the release before ended the build while both ran: it does not know the hold, so it
// neither says how it is closed nor closes it.
func TestCredit_EndedByAnOldPod(t *testing.T) {
	for name, charged := range map[string]bool{"after it ran": true, "before it ran": false} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			b := e.submit(t)
			if charged {
				e.report(t, b.ID, builds.StatusRunning, 0)
			}
			e.clock.Advance(4 * time.Minute)
			if _, err := e.store.Update(bg, b.ID, func(curr *builds.Build) error {
				now := e.clock.Now()
				curr.Status, curr.FinishedAt = builds.StatusFailed, &now
				if charged {
					curr.SettledAt, curr.ProviderID = &now, "mac-1"
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			e.clock.Advance(2 * time.Minute)
			got := e.reconcile(t, b.ID)
			want := 0
			if charged {
				want = 4
			}
			if h := e.credit.Hold(b.ID); h.Open || h.ChargedMinutes != want || got.Hold.Open || got.Hold.Hold != h.Hold {
				t.Fatalf("%+v, the build says %+v", h, got.Hold)
			}
		})
	}
}

// build-gateway is killed after each step: before each and after each request to billing-svc
// its database does not answer either, as if the pod had gone. Pods that come later finish the
// build, and it is charged once.
func TestCredit_KilledAfterEachStep(t *testing.T) {
	gone := errors.New("the pod is gone")
	for _, c := range []struct {
		step string
		done bool
	}{
		{credittest.Reserve, false}, {credittest.Reserve, true},
		{credittest.Good, false}, {credittest.Good, true},
		{credittest.Close, false}, {credittest.Close, true},
	} {
		t.Run(fmt.Sprintf("%s, answered: %v", c.step, c.done), func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 10*credit.Grid)
			live := e.store
			dying := &dyingStore{Store: live}
			kills := 0
			e.credit.Lose(func(step, _ string, done bool) error {
				if step == c.step && done == c.done && kills == 0 {
					kills++
					dying.dead = true
					return gone
				}
				return nil
			})
			e.store = dying
			reborn := func() {
				if dying.dead {
					dying = &dyingStore{Store: live}
					e.store = dying
				}
			}
			order := minutesOf(keyed("k-1"), 600)
			b, err := e.submit2("ws-1", order)
			if dying.dead {
				if err == nil {
					t.Fatal("no error from a pod that was killed")
				}
				reborn()
				if b, err = e.submit2("ws-1", order); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if _, err = e.gateway().Job(bg, b.ID); err == nil {
					break
				}
				reborn()
			}
			if err != nil {
				t.Fatal(err)
			}
			e.report(t, b.ID, builds.StatusRunning, 0)
			e.clock.Advance(7 * time.Minute)
			_, _ = e.gateway().UpdateStatus(bg, b.ID, builds.StatusSucceeded, "", "mac-1", 0)
			reborn()
			e.clock.Advance(2 * time.Minute)
			e.reconcile(t, b.ID)
			if kills != 1 {
				t.Fatal("this step was never reached")
			}
			e.wantCharged(t, b.ID, 7)
			if all := e.credit.Builds(); len(all) != 1 || len(e.disp.Submissions()) != 1 || e.credit.Available("ws-1") != 6*credit.Grid+credit.Grid/2 {
				t.Fatalf("holds %v, %d submissions, left %s", all, len(e.disp.Submissions()), e.credit.Available("ws-1"))
			}
		})
	}
}

// dyingStore is the store of a pod that can stop to exist.
type dyingStore struct {
	builds.Store
	dead bool
}

var errDead = errors.New("no pod any more")

func (s *dyingStore) Update(ctx context.Context, id string, f func(*builds.Build) error) (*builds.Build, error) {
	if s.dead {
		return nil, errDead
	}
	return s.Store.Update(ctx, id, f)
}

func (s *dyingStore) RemoveUnpaid(ctx context.Context, id string) error {
	if s.dead {
		return errDead
	}
	return s.Store.RemoveUnpaid(ctx, id)
}

// cancelled ends a build by its customer.
func (e *restartEnv) cancelled(t *testing.T, id string) {
	t.Helper()
	if _, err := e.gateway().Cancel(bg, "ws-1", id, ""); err != nil {
		t.Fatal(err)
	}
	e.report(t, id, builds.StatusCancelled, -1)
}

// Its end can be told more than once, but its credit comes back only once.
func TestCredit_CancelledWhileItWaits(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 10*credit.Grid)
	b := e.submitted(t, minutesOf(validSubmit(), 600))
	e.cancelled(t, b.ID)
	for range 2 {
		_, _ = e.gateway().UpdateStatus(bg, b.ID, builds.StatusCancelled, "", "mac-1", -1)
		e.clock.Advance(2 * time.Minute)
		e.reconcile(t, b.ID)
	}
	e.wantCharged(t, b.ID, 0)
	if left := e.credit.Available("ws-1"); left != 10*credit.Grid {
		t.Fatalf("left: %s", left)
	}
}
