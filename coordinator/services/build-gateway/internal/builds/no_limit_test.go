package builds_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// A phone in the browser runs until somebody ends it. The clock passes everything that once
// ended an order: 10 minutes, its two hours, the ten hours of the reaper, days and a year. Every
// time a pod looks that has just started, and half of the time workloads-svc does not answer it.
func TestNoTimeLimit(t *testing.T) {
	e := newRestartEnv(t)
	req := validSubmit()
	req.DemoID, req.TimeoutSecs = "demo-1", builds.NoTimeLimit
	b, err := e.gateway().Submit(context.Background(), "ws-1", "u-1", "free", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.gateway().UpdateStatus(context.Background(), b.ID, builds.StatusRunning, "", "mac-1", 0); err != nil {
		t.Fatal(err)
	}
	begun := e.clock.Now()
	e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: begun})
	for _, ran := range []time.Duration{11 * time.Minute, 121 * time.Minute, 11 * time.Hour, 25 * time.Hour, 8 * 24 * time.Hour, 100 * 24 * time.Hour, 500 * 24 * time.Hour} {
		e.clock.Advance(begun.Add(ran).Sub(e.clock.Now()))
		for _, away := range []error{errors.New("workloads-svc does not answer"), nil} {
			e.disp.FailLookups(away)
			if got := e.reconcile(t, b.ID); got.Status != builds.StatusRunning {
				t.Fatalf("after %s, with %v, it is %s: %+v", ran, away, got.Status, got.StatusNote)
			}
		}
	}
	if len(e.disp.Cancels()) != 0 {
		t.Errorf("cancelled: %v", e.disp.Cancels())
	}
	// It can be ended all the same.
	if _, err := e.gateway().Cancel(context.Background(), "ws-1", b.ID, "over"); err != nil {
		t.Fatal(err)
	}
	if c := e.disp.Cancels(); len(c) != 1 || c[0] != b.ID {
		t.Errorf("cancelled: %v", c)
	}
}

// The number is that of an order without a limit, and nobody else can use it: a build says how
// long it may take, up to two hours.
func TestNoTimeLimit_NotForBuilds(t *testing.T) {
	e := newRestartEnv(t)
	for name, req := range map[string]builds.SubmitRequest{
		"a build":             {TimeoutSecs: builds.NoTimeLimit},
		"a phone, one second": {DemoID: "demo-1", TimeoutSecs: builds.NoTimeLimit - 1},
		"a phone, one more":   {DemoID: "demo-1", TimeoutSecs: builds.NoTimeLimit + 1},
	} {
		whole := validSubmit()
		whole.DemoID, whole.TimeoutSecs = req.DemoID, req.TimeoutSecs
		_, err := e.gateway().Submit(context.Background(), "ws-1", "u-1", "free", whole)
		var bad *builds.ErrValidation
		if !errors.As(err, &bad) || bad.Field != "timeout_secs" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
