package vpn

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// What several connections do to each other: they come at once, are given up while they open, and wait for a place.

// slowTable takes as long as a database does, and hears when the one who asks goes away.
type slowTable struct {
	*inMemory
	takes time.Duration
	fails func() bool
}

func (s *slowTable) Find(ctx context.Context, pass string) (Device, error) {
	select {
	case <-time.After(s.takes):
	case <-ctx.Done():
		return Device{}, ctx.Err()
	}
	if s.fails != nil && s.fails() {
		return Device{}, errors.New("the database is away for a moment")
	}
	return s.inMemory.Find(ctx, pass)
}

// isCountedAndEnds checks that a connection that stands is one that the door knows.
func (w *world) isCountedAndEnds(t *testing.T, d Device, conn *tunnel) {
	t.Helper()
	conn.says(t, strings.Repeat("x", 1<<20))
	w.count(t.Context())
	if got := w.table.today(d.ID); got < 2<<20 {
		t.Errorf("%d bytes are counted", got)
	}
	if err := w.Passes.End(t.Context(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	w.End(d.ID)
	conn.breaksOff(t)
}

// One connection is given up while its pass is looked up, and another one waits behind it.
func TestOneIsGivenUpWhileAnotherWaits(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	p := w.phone(pass)
	p.refusal(t, "nothing") // its connection to us stands
	w.forget()
	w.Passes = &slowTable{inMemory: w.table, takes: 50 * time.Millisecond}
	ctx, giveUp := context.WithCancel(t.Context())
	go func() { _, _ = p.connect(ctx, "shop.example:443") }()
	time.Sleep(10 * time.Millisecond)
	time.AfterFunc(10*time.Millisecond, giveUp)
	conn := p.mustConnect(t, "shop.example:443")
	if conn.resp.StatusCode != http.StatusOK {
		t.Fatal(conn.resp.Status)
	}
	w.isCountedAndEnds(t, d, conn)
}

// The database is away for one question while a phone opens some connections at once.
func TestOneQuestionFails(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	var failed atomic.Bool
	w.Passes = &slowTable{inMemory: w.table, takes: 10 * time.Millisecond, fails: func() bool { return failed.CompareAndSwap(false, true) }}
	p := w.phone(pass)
	var all sync.WaitGroup
	stand := make(chan *tunnel, 6)
	for range cap(stand) {
		all.Go(func() {
			if conn, err := p.connect(t.Context(), "shop.example:443"); err == nil && conn.resp.StatusCode == http.StatusOK {
				stand <- conn
			}
		})
	}
	all.Wait()
	stand <- p.mustConnect(t, "shop.example:443") // at the latest now one does
	close(stand)
	var open []*tunnel
	for conn := range stand {
		if conn.resp.StatusCode != http.StatusOK {
			t.Fatal(conn.resp.Status)
		}
		conn.says(t, "hello")
		open = append(open, conn)
	}
	w.isCountedAndEnds(t, d, open[0])
	for _, conn := range open[1:] {
		conn.breaksOff(t)
	}
}

// Whatever happens at once: as long as a connection is in and need not end, the list has its device.
func TestWhoeverIsInIsInTheList(t *testing.T) {
	w := newWorld(t)
	_, pass := w.device(t)
	w.Passes = &slowTable{inMemory: w.table, takes: 100 * time.Microsecond, fails: func() bool { return rand.IntN(4) == 0 }}
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	var in, out atomic.Int64
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			for ctx.Err() == nil {
				given, giveUp := context.WithTimeout(ctx, time.Duration(rand.IntN(300))*time.Microsecond)
				v, err := w.enter(given, pass)
				giveUp()
				if err != nil {
					out.Add(1)
					continue
				}
				in.Add(1)
				time.Sleep(time.Duration(rand.IntN(300)) * time.Microsecond)
				if known := w.all()[pass]; known != v.dev && v.ends.Err() == nil {
					t.Error("it is in, and nobody knows it")
				}
				v.leave()
			}
		})
	}
	all.Go(func() {
		for ctx.Err() == nil {
			w.forget()
		}
	})
	all.Wait()
	if in.Load() == 0 || out.Load() == 0 {
		t.Errorf("%d were in, %d were not", in.Load(), out.Load())
	}
}

// borrowed is what the server gives to a handler. After the handler has returned it is nobody's, and a server that
// is asked for something then dies.
type borrowed struct {
	http.ResponseWriter
	stands  func()
	asked   chan struct{}
	over    atomic.Bool
	tooLate atomic.Bool
}

func (b *borrowed) WriteHeader(status int) { b.ResponseWriter.WriteHeader(status); b.stands() }

func (b *borrowed) SetWriteDeadline(time.Time) error {
	defer close(b.asked)
	time.Sleep(100 * time.Millisecond)
	b.tooLate.Store(b.over.Load())
	return nil
}

func TestNothingTouchesTheAnswerAfterTheEnd(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	body, _ := io.Pipe()
	r := httptest.NewRequestWithContext(ctx, http.MethodConnect, "https://shop.example:443", body)
	r.Host, r.ProtoMajor = "shop.example:443", 2
	r.Header.Set(passHeader, pass)
	b := &borrowed{ResponseWriter: httptest.NewRecorder(), stands: giveUp, asked: make(chan struct{})}
	func() {
		defer func() {
			if is := recover(); is != nil && is != http.ErrAbortHandler { //nolint:errorlint // it is this very one
				panic(is)
			}
		}()
		w.ServeHTTP(b, r)
	}()
	b.over.Store(true)
	select {
	case <-b.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("it is never asked to stop writing")
	}
	if b.tooLate.Load() {
		t.Error("it is asked for something after the handler has returned")
	}
}

// Somebody turns a page: connections are given up while they open. Not one of them may end the program.
func TestGivenUpWhileItOpens(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	p := w.phone(pass)
	const atOnce = 20
	var gave, stood atomic.Int64
	within := 2 * time.Millisecond // some of each round are through by then, also where this machine is slow
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		var all sync.WaitGroup
		before := gave.Load()
		for range atOnce {
			all.Go(func() {
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				time.AfterFunc(rand.N(within), giveUp)
				conn, err := p.connect(ctx, "shop.example:443")
				if err != nil {
					gave.Add(1)
					return
				}
				_ = conn.resp.Body.Close()
				_ = conn.Close()
				stood.Add(1)
			})
		}
		all.Wait()
		switch gave.Load() - before {
		case atOnce:
			within *= 2
		case 0:
			within = max(within/2, time.Microsecond)
		}
		if !w.line.Alive(home) {
			w.its.connect(t, w.line)
		}
	}
	if gave.Load() < atOnce || stood.Load() < atOnce {
		t.Errorf("%d were given up, %d stood", gave.Load(), stood.Load())
	}
	eventually(t, "all places are free", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.ways) == 0
	})
}

// One device has every place, and its connections only stand there.
func TestThePlacesOfAComputer(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	_, otherPass := w.device(t)
	p := w.phone(pass)
	var first *tunnel
	for range places {
		if first = p.mustConnect(t, "shop.example:443"); first.resp.StatusCode != http.StatusOK {
			t.Fatal(first.resp.Status)
		}
	}
	// A question for the yes and a request for a customer's program get through at once.
	if !w.Yes(t.Context(), home) {
		t.Error("nobody can ask for the yes any more")
	}
	ctx, late := context.WithTimeout(t.Context(), time.Second)
	defer late()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/", nil)
	resp, err := w.line.Do(ctx, home, strings.Repeat("0", 32), req)
	if err != nil {
		t.Fatalf("a customer does not get through: %v", err)
	}
	_ = resp.Body.Close()

	// The other device waits, and gets the first place that is free.
	came := make(chan *tunnel, 1)
	go func() {
		conn, err := w.phone(otherPass).connect(t.Context(), "shop.example:443")
		if err != nil {
			t.Error(err)
		}
		came <- conn
	}()
	select {
	case conn := <-came:
		t.Fatalf("it does not wait: %+v", conn)
	case <-time.After(300 * time.Millisecond):
	}
	_ = first.Close()
	_ = first.resp.Body.Close()
	select {
	case conn := <-came:
		if conn == nil || conn.resp.StatusCode != http.StatusOK {
			t.Fatalf("%+v", conn)
		}
		conn.says(t, "it was worth it")
	case <-time.After(5 * time.Second):
		t.Fatal("it waits still")
	}
}

func TestWhoWaitsLongestGetsThePlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &Door{}
		all := make([]func(), places)
		for i := range all {
			var err error
			if all[i], err = d.place(t.Context(), home); err != nil {
				t.Fatal(err)
			}
		}
		// Each computer has its own.
		if free, err := d.place(t.Context(), "another"); err != nil {
			t.Error(err)
		} else {
			free()
		}
		type got struct {
			who  int
			free func()
			err  error
		}
		came := make(chan got, 4)
		ctx, hangUp := context.WithCancel(t.Context())
		for who, ctx := range []context.Context{t.Context(), ctx, t.Context(), t.Context()} {
			go func() {
				free, err := d.place(ctx, home)
				came <- got{who, free, err}
			}()
			synctest.Wait()
		}
		all[0]()
		if first := <-came; first.who != 0 || first.err != nil {
			t.Errorf("%+v", first)
		} else {
			all[0] = first.free
		}
		hangUp()
		if gone := <-came; gone.who != 1 || !errors.Is(gone.err, context.Canceled) {
			t.Errorf("%+v", gone)
		}
		all[1]()
		if next := <-came; next.who != 2 || next.err != nil {
			t.Errorf("%+v", next)
		} else {
			all[1] = next.free
		}
		began := time.Now()
		if last := <-came; last.who != 3 || !errors.Is(last.err, errMany) || time.Since(began) != waitsFor {
			t.Errorf("%+v after %v", last, time.Since(began))
		}
		for _, free := range all {
			free()
		}
		if len(d.ways) != 0 {
			t.Error("the way of a computer that nobody uses is kept")
		}
	})
}
