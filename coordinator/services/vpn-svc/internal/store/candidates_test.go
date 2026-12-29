package store

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

// counting is a store that only counts the rounds; the first one fails.
type counting struct {
	Store
	rounds chan int
	n      int
}

func (c *counting) CleanupExpiredCandidates(context.Context) error {
	c.n++
	c.rounds <- c.n
	if c.n == 1 {
		return errors.New("the database is away")
	}
	return nil
}

func TestCleanCandidates_GoesOnAfterARoundThatFailed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &counting{rounds: make(chan int)}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		CleanCandidates(ctx, st, time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	for want := 1; want <= 3; want++ {
		select {
		case got := <-st.rounds:
			if got != want {
				t.Fatalf("round %d, want %d", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("round %d did not come", want)
		}
	}
	cancel()
	for {
		select {
		case <-st.rounds: // one that was under way
		case <-ended:
			return
		case <-time.After(10 * time.Second):
			t.Fatal("it goes on after its context ended")
		}
	}
}
