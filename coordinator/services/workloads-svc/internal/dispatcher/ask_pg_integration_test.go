//go:build integration

package dispatcher

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// Many Macs wait, and the pool of the service stays free for the others.
func TestPostgres_AskHoldsNoConnection(t *testing.T) {
	e := newBuildEnv(t)
	cfg, err := pgxpool.ParseConfig(pgDSN())
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(bg, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	d := New(store.NewPostgres(pool), slog.New(slog.DiscardHandler))
	go d.Store.Listen(t.Context(), d.Log)

	const macs = 20
	var answers []<-chan heard
	for i := range macs {
		m := newMac(fmt.Sprintf("mac-%d", i))
		e.first(d, m)
		answers = append(answers, asks(bg, d, m, 2*time.Second))
	}
	time.Sleep(500 * time.Millisecond)
	if n := pool.Stat().AcquiredConns(); n != 0 {
		t.Errorf("%d of 2 connections are taken while %d Macs wait", n, macs)
	}
	ctx, cancel := context.WithTimeout(bg, time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		t.Errorf("nobody else gets a connection: %v", err)
	}
	for _, answer := range answers {
		if h := <-answer; h.err != nil {
			t.Error(h.err)
		}
	}
}

// The connection of the news breaks (the database moves to another machine), and an order comes meanwhile.
func TestPostgres_ListensAgain(t *testing.T) {
	e := newBuildEnv(t)
	d := e.listening()
	e.first(d, newMac("mac-1"))
	answer := asks(bg, d, newMac("mac-1"), long)
	waits(t, answer)
	pool := openPG(t)
	execPG(t, pool, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND query LIKE 'LISTEN %'`)
	w := e.submit(d)
	h := <-answer
	if h.err != nil || len(h.got) != 1 || h.got[0].Build.ID != w.ID || h.took > listenAgainMost {
		t.Fatalf("it hears %+v, want the build as soon as the pod listens again", h)
	}
}

// listenAgainMost is the pause before it tries again, and what a slow machine needs besides.
const listenAgainMost = 6 * time.Second
