package vpndirect

import (
	"context"
	"errors"
	"testing"
	"time"

	server "github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
)

// Our server looks whether people get out through a home, as a guest of its own that goes through us. Then the time
// counts in which the home is there for others.
func TestOurOwnVisit(t *testing.T) {
	said := make(chan error, 10)
	w := newWorld()
	t.Cleanup(func() { close(w.ended) })
	up, down := line(between/2, 50, 0)
	s := setUp(t, w, homes[1].make(w, up, down), toServer, func(c *server.Config) {
		c.Visit = func(ctx context.Context, dial server.Dial) error {
			began := time.Now()
			c, err := dial(ctx, "tcp", "shop.example:80")
			if err == nil {
				_ = c.Close()
				if c, err := dial(ctx, "tcp", "inside.example:80"); err == nil {
					_ = c.Close()
					said <- errors.New("a visit gets into the home")
				}
			}
			t.Logf("it took %v", time.Since(began))
			said <- err
			return err
		}
	})
	s.opens(true, 1, 10_000_000)
	select {
	case err := <-said:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("nobody comes")
	}
	s.until(5*time.Second, "the time of the home counts", func() bool {
		d, _ := s.guests.SharedSince(t.Context(), "ann", 7)
		return d > 0
	})
	s.until(5*time.Second, "the home has nobody any more", func() bool { return len(s.says().Status.Guests) == 0 })
}
