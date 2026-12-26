package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The question of a Mac waits at a service that runs like the real one, and is answered by an order,
// and by the end of the service.
func TestPollWait(t *testing.T) {
	const mac, wait, atOnce = "11111111-1111-4111-8111-111111111111", 9 * time.Second, 3 * time.Second
	quiet := slog.New(slog.DiscardHandler)
	st := store.NewInMemory()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	addr, stopped := freeport.Addr(t), make(chan error, 1)
	go func() {
		stopped <- sharedserver.Run(ctx, sharedserver.Options{
			ListenAddr: addr, Logger: quiet, LongLivedStreams: true, StayFor: time.Second,
			Mount: Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, quiet), Log: quiet, PollWait: wait}),
		})
	}()

	type answer struct {
		Count  int
		Active []string
		status int
		err    error
		took   time.Duration
	}
	ask := func() <-chan answer {
		c := make(chan answer, 1)
		go func() {
			begun := time.Now()
			var a answer
			defer func() { a.took = time.Since(begun); c <- a }()
			resp, err := http.Get("http://" + addr + "/v1/providers/" + mac + "/assigned-workloads?protocol=2")
			if err != nil {
				a.err = err
				return
			}
			defer resp.Body.Close()
			a.err, a.status = json.NewDecoder(resp.Body).Decode(&a), resp.StatusCode
		}()
		return c
	}
	waits := func(c <-chan answer) {
		t.Helper()
		select {
		case a := <-c:
			t.Fatalf("answered with nothing new: %+v", a)
		case <-time.After(300 * time.Millisecond):
		}
	}

	var a answer
	for range 100 { // until it listens
		if a = <-ask(); a.err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if a.err != nil || a.status != http.StatusOK || a.took > atOnce {
		t.Fatalf("the first question: %+v", a)
	}

	c := ask()
	waits(c)
	if err := st.CreateWorkload(ctx, &store.Workload{
		ID: uuid.NewString(), Type: store.TypeIOSBuild, IOSBuild: &store.IOSBuildSpec{BuildCommand: "make"},
	}); err != nil {
		t.Fatal(err)
	}
	if a := <-c; a.err != nil || a.status != http.StatusOK || a.Count != 1 || len(a.Active) != 1 || a.took > atOnce {
		t.Fatalf("an order comes: %+v", a)
	}

	// The pod goes: the Mac asks the next one, and does not wait here for its connection to be cut.
	c = ask()
	waits(c)
	stop()
	told := time.Now()
	if a := <-c; a.err != nil || a.status != http.StatusOK || time.Since(told) > atOnce {
		t.Errorf("the service is told to stop: %+v", a)
	}
	if a := <-ask(); a.err == nil && a.took > atOnce { // it still takes calls for a second
		t.Errorf("a question after that waits: %+v", a)
	}
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}
