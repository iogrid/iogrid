package inside

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

// carry brings the packets of one end to the other, each after the same time, but for those that are lost.
func carry(from, to tun.Device, after time.Duration, lost func(size int) bool) {
	type packet struct {
		at time.Time
		b  []byte
	}
	way := make(chan packet, 1<<16)
	go func() {
		for p := range way {
			time.Sleep(time.Until(p.at))
			_, _ = to.Write([][]byte{p.b}, 0)
		}
	}()
	defer close(way)
	into, sizes := make([][]byte, batch), make([]int, batch)
	for i := range into {
		into[i] = make([]byte, 1500)
	}
	for {
		n, err := from.Read(into, sizes, 0)
		if err != nil {
			return
		}
		at := time.Now().Add(after)
		for i := range n {
			if !lost(sizes[i]) {
				way <- packet{at, bytes.Clone(into[i][:sizes[i]])}
			}
		}
	}
}

// Whoever goes from one network into another loses what was on the way: some of it, and then everything for a moment.
// An upload goes on when packets arrive again: 10 MB take 1 to 6 s here, and with the fault that this is about they never
// end. Which packets are lost is counted and not left to chance.
func TestAnUploadGoesOnAfterAGap(t *testing.T) {
	const start = 2000 // by then many packets are on the way
	const limit = 40 * time.Second
	for _, gap := range []struct{ lost, arrive int }{{47, 160}, {50, 30}, {5, 100}, {100, 100}, {1, 60}, {0, 0}} {
		t.Run(fmt.Sprintf("%d lost, %d arrive, then nothing", gap.lost, gap.arrive), func(t *testing.T) {
			t.Parallel()
			device, home := netip.MustParseAddr("198.18.111.2"), netip.MustParseAddr("198.18.111.1")
			a, err := New(device, home, 1280)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = a.Close() }()
			b, err := New(home, home, 1280)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = b.Close() }()
			count, back := 0, time.Time{}
			go carry(a, b, 20*time.Millisecond, func(size int) bool {
				if size < 1000 && back.IsZero() {
					return false
				}
				count++
				switch n := count - start; {
				case n < 0 || n >= gap.lost && n < gap.lost+gap.arrive:
					return false
				case n < gap.lost:
					return true
				case back.IsZero():
					back = time.Now().Add(250 * time.Millisecond)
				}
				return time.Now().Before(back)
			})
			go carry(b, a, 20*time.Millisecond, func(int) bool { return false })

			l, err := b.Listen(80)
			if err != nil {
				t.Fatal(err)
			}
			sent := make([]byte, 10<<20)
			_, _ = rand.NewChaCha8([32]byte{}).Read(sent)
			type got struct {
				sum [32]byte
				err error
			}
			came := make(chan got, 1)
			go func() {
				c, err := l.Accept()
				if err != nil {
					came <- got{err: err}
					return
				}
				all, err := io.ReadAll(c)
				came <- got{sha256.Sum256(all), err}
				_ = c.Close()
			}()
			c, err := a.DialContext(t.Context(), "tcp", "198.18.111.1:80")
			if err != nil {
				t.Fatal(err)
			}
			began := time.Now()
			_ = c.SetDeadline(began.Add(limit))
			if n, err := c.Write(sent); err != nil {
				t.Fatalf("it stands still after %d bytes: %v", n, err)
			}
			_ = c.Close()
			select {
			case is := <-came:
				if is.err != nil || is.sum != sha256.Sum256(sent) {
					t.Fatalf("other bytes than were sent: %v", is.err)
				}
			case <-time.After(limit):
				t.Fatal("the end never arrives")
			}
			t.Logf("10 MB in %v", time.Since(began).Round(time.Millisecond))
		})
	}
}
