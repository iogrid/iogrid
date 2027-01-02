package computer

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net/netip"
	"regexp"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

// A network that has held everything back lets it through at once, and both ends begin at the same moment. The way is open
// right after that, and not only when WireGuard begins anew. An exit that begins alone is heard.
func TestBothBegin(t *testing.T) {
	here, there := netip.MustParseAddr("10.66.0.2"), netip.MustParseAddr("10.66.0.1")
	for _, isHere := range []bool{true, false} {
		t.Run(fmt.Sprintf("this end too: %t", isHere), func(t *testing.T) {
			t.Parallel()
			ours, theirs := tuntest.NewChannelTUN(), tuntest.NewChannelTUN()
			we := up(t, wireGuard(ours.TUN(), &outside{}))
			way := conn.NewStdNetBind()
			if isHere {
				way = crosses(way)
			}
			they := up(t, device.NewDevice(theirs.TUN(), way, device.NewLogger(device.LogLevelSilent, "")))
			meet(t, we, they, 1, 2)
			meet(t, they, we, 2, 1)
			for range 3 {
				go func() { theirs.Outbound <- tuntest.Ping(here, there) }()
				if isHere {
					ours.Outbound <- tuntest.Ping(there, here)
					arrives(t, theirs, "there")
				}
				arrives(t, ours, "here")
			}
		})
	}
}

func arrives(t *testing.T, at *tuntest.ChannelTUN, where string) {
	select {
	case <-at.Inbound:
	case <-time.After(3 * time.Second): // WireGuard would ask again after 5
		t.Fatal("nothing arrives " + where)
	}
}

// crossing is a network that takes its time, and on which the first that each end sends crosses: neither arrives before both
// are on the way, however busy this machine is.
type crossing struct {
	conn.Bind
	both       sync.WaitGroup
	sent, came sync.Once
}

const onTheWay = 30 * time.Millisecond

func crosses(way conn.Bind) conn.Bind {
	c := &crossing{Bind: way}
	c.both.Add(2)
	return c
}

func (c *crossing) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	all, port, err := c.Bind.Open(port)
	for i, receive := range all {
		all[i] = func(into [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
			n, err := receive(into, sizes, from)
			if err == nil {
				c.came.Do(c.both.Done)
				c.both.Wait()
			}
			time.Sleep(onTheWay)
			return n, err
		}
	}
	return all, port, err
}

func (c *crossing) Send(messages [][]byte, to conn.Endpoint) error {
	var all [][]byte
	for _, m := range messages {
		all = append(all, bytes.Clone(m))
	}
	c.sent.Do(c.both.Done)
	time.AfterFunc(onTheWay, func() {
		c.both.Wait()
		_ = c.Bind.Send(all, to)
	})
	return nil
}

func up(t *testing.T, d *device.Device) *device.Device {
	t.Cleanup(d.Close)
	if err := d.Up(); err != nil {
		t.Fatal(err)
	}
	return d
}

// meet tells one end its own key and where the other one is.
func meet(t *testing.T, d, other *device.Device, own, others byte) {
	said, err := other.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	port := regexp.MustCompile(`listen_port=(\d+)`).FindStringSubmatch(said)
	key := func(of byte) []byte { return bytes.Repeat([]byte{of}, 32) }
	public, err := curve25519.X25519(key(others), curve25519.Basepoint)
	if err != nil || port == nil {
		t.Fatal(port, err)
	}
	if err := d.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%s\nallowed_ip=0.0.0.0/0\n",
		hex.EncodeToString(key(own)), hex.EncodeToString(public), port[1])); err != nil {
		t.Fatal(err)
	}
}
