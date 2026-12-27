package direct_test

import (
	"bytes"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// Between two providers that are connected badly the way over our service is the quicker one. Then that is used.
func TestASlowerWayIsNotTaken(t *testing.T) {
	t.Parallel()
	s := near(port, port)
	s.between = 100 * time.Millisecond
	w := newWorld(t, s)
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 4*time.Second); now != nil {
		t.Fatalf("it takes the way that needs %s", now.Time)
	}
	now := end.Nearest()[0].Now()
	if now.Way != direct.ByRelay || now.Type != direct.Slower || now.Time > 100*time.Millisecond {
		t.Errorf("%+v", now)
	}
	w.get(w.local(end).URL+"/x", "GET /x host=localhost\n")
}

// A direct way that becomes slower than ours is left, though it still answers.
func TestAWayThatBecomesSlowerIsLeft(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, port))
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	stop, gap := w.ticks(w.local(end).URL) // it is in use
	w.detour.Store(int64(200 * time.Millisecond))
	took, now := w.waitFor(end, direct.ByRelay, 60*time.Second)
	if now == nil || now.Type != direct.Slower {
		t.Fatalf("it stays there: %+v", end.Nearest()[0].Now())
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	t.Logf("BETTER|the direct way becomes 200 ms longer|over our service after %.0f s|longest silence in a stream %d ms|", took.Seconds(), gap().Milliseconds())
}

// What the usual control sends over a way that loses packets is a fraction of what goes over our service.
func TestALargeUploadOverAWayThatLosesPackets(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, port))
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	w.loses.Store(30)
	time.Sleep(2 * time.Second)
	const size = 40 << 20
	began, done := time.Now(), make(chan error, 1)
	go func() {
		answer, err := http.Post(w.local(end).URL+"/up", "text/plain", bytes.NewReader(make([]byte, size))) //nolint:gosec,noctx // ours
		if err == nil {
			_, err = io.Copy(io.Discard, answer.Body)
			_ = answer.Body.Close()
		}
		done <- err
	}()
	for time.Since(began) < 30*time.Second {
		if now := end.Nearest()[0].Now(); now != nil && now.Way == direct.ByRelay && now.Type == direct.Loses {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	left := time.Since(began)
	if now := end.Nearest()[0].Now(); now.Type != direct.Loses {
		t.Fatalf("it stays on the way that loses: %+v", now)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	t.Logf("BETTER|3 %% lost, 40 MB to the home|over our service for good after %.0f s|%.0f Mbit/s in all|", left.Seconds(), speedOf(size, time.Since(began)))
}

func speedOf(size int, d time.Duration) float64 { return float64(size) * 8 / 1e6 / d.Seconds() }
