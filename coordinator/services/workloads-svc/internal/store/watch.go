package store

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// watchers are the questions of Macs that wait for something new. The zero value is ready.
type watchers struct {
	mu   sync.Mutex
	macs map[chan struct{}]string // by whom it is
}

func (w *watchers) watch(providerID string) (<-chan struct{}, func()) {
	news := make(chan struct{}, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.macs == nil {
		w.macs = map[chan struct{}]string{}
	}
	w.macs[news] = providerID
	return news, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.macs, news)
	}
}

// tell wakes the questions of one Mac, or with everyMac those of all.
func (w *watchers) tell(providerID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for news, of := range w.macs {
		if providerID != everyMac && providerID != of {
			continue
		}
		select {
		case news <- struct{}{}:
		default: // it has not looked yet since the last time
		}
	}
}

// everyMac stands for all of them: something is in the queue.
const everyMac = ""

// concerned are those that have to hear of a change to a build, a being its attempt or nil.
func concerned(w *Workload, a *Assignment) (macs []string) {
	if !w.IsBuild() {
		return nil
	}
	if w.Status == StatusQueued {
		return []string{everyMac}
	}
	if a != nil {
		return []string{a.ProviderID}
	}
	return nil
}

// newsChannel is where the pods tell each other of builds. The text is what tell takes.
const newsChannel = "workloads_builds"

// notify tells every pod once the transaction is committed, and never if it is not.
func notify(ctx context.Context, tx pgx.Tx, macs []string) error {
	for _, mac := range macs {
		if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, newsChannel, mac); err != nil {
			return fmt.Errorf("tell the other pods: %w", err)
		}
	}
	return nil
}

func (p *pgStore) Watch(providerID string) (<-chan struct{}, func()) {
	return p.watchers.watch(providerID)
}

// Listen has one connection for the whole pod, beside those of the pool. While it is broken nobody is
// woken, and each question waits its full time: a Mac hears of a build with its next one, as if
// nobody waited.
func (p *pgStore) Listen(ctx context.Context, log *slog.Logger) {
	for {
		err := p.listen(ctx)
		if ctx.Err() != nil {
			return
		}
		log.Warn("the news about builds is broken off, trying again", slog.String("error", err.Error()))
		select {
		case <-ctx.Done():
			return
		case <-time.After(listenAgain):
		}
	}
}

const listenAgain = 2 * time.Second

func (p *pgStore) listen(ctx context.Context) error {
	of, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	conn := of.Hijack() // the pool opens another one in its place
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = conn.Close(ctx)
	}()
	if _, err := conn.Exec(ctx, `LISTEN `+newsChannel); err != nil {
		return err
	}
	p.watchers.tell(everyMac) // whatever has come while nobody listened
	for {
		news, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		p.watchers.tell(news.Payload)
	}
}

func (m *memStore) Watch(providerID string) (<-chan struct{}, func()) {
	return m.watchers.watch(providerID)
}

func (m *memStore) tell(macs []string) {
	for _, mac := range macs {
		m.watchers.tell(mac)
	}
}

// Listen has nothing to do: there is no other pod.
func (m *memStore) Listen(context.Context, *slog.Logger) {}
