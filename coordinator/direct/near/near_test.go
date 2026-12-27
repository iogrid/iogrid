package near

import (
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct/meet"
)

// A way is given up when nobody has asked for it for a while, and never under a request that is still open.
func TestAWayStaysUnderAnOpenRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &Near{ctx: t.Context(), runs: map[string]*way{}}
		to := &way{run: meet.Run{ID: "run"}, stop: func() {}}
		n.add(to)
		there := func() bool {
			synctest.Wait()
			n.mu.Lock()
			defer n.mu.Unlock()
			return n.runs["run"] == to
		}
		if n.take(to.run) != to {
			t.Fatal("another way")
		}
		body := until(io.NopCloser(strings.NewReader("a stream")), func() { n.free(to) })
		time.Sleep(5 * idleFor)
		if !there() {
			t.Fatal("it is cut under a request")
		}
		_, _ = io.ReadAll(body)
		time.Sleep(idleFor - time.Second)
		if !there() {
			t.Fatal("too early")
		}
		time.Sleep(2 * time.Second)
		if there() {
			t.Fatal("it stays for ever")
		}
	})
}

type both struct{ io.ReadWriteCloser }

// A request that became another protocol goes both ways, and its answer has to be writable.
func TestABodyInBothDirectionsStaysOne(t *testing.T) {
	over := 0
	if _, ok := until(both{}, func() { over++ }).(io.Writer); !ok {
		t.Error("nobody can write to it any more")
	}
	if _, ok := until(io.NopCloser(strings.NewReader("")), func() { over++ }).(io.Writer); ok {
		t.Error("an ordinary answer takes writes")
	}
}
