package entry

import (
	"bytes"
	"net/netip"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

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
		c.Bind.Send(all, to)
	})
	return nil
}

// soon is before WireGuard would ask again.
const soon = 3 * time.Second

// A network that has held everything back lets it through at once, and the phone and a computer of the network begin at the
// same moment. The way is open right after that, and not only when WireGuard begins anew.
func TestBothBegin(t *testing.T) {
	for _, where := range []string{"exit", "entry"} {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			mine, mineAtEntry := newKey(t), newKey(t)
			network := map[string]conn.Bind{"exit": conn.NewStdNetBind(), "entry": conn.NewStdNetBind()}
			network[where] = crosses(network[where])
			first, second := newComputerIn(t, network["entry"], "entry", mineAtEntry, atEntry), newComputerIn(t, network["exit"], "exit", mine, atExit)
			first.forward(t)
			second.echo(t)
			settings := "private_key=" + mine.private + "\n" + second.asPeer()
			if where == "entry" {
				settings += "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.asPeer()
			}
			p := newPhoneWith(t, mine, func(key) string { return settings })
			if where == "entry" {
				first.begins(t, mineAtEntry, atEntry, port(t, p.entry))
			} else {
				second.begins(t, mine, atExit, port(t, p))
			}
			begun := time.Now()
			if err := p.page(t, atExit, 100); err != nil || time.Since(begun) > soon {
				t.Errorf("the way is open after %v: %v", time.Since(begun), err)
			}
		})
	}
}

// A computer that begins alone is heard.
func TestTheExitBegins(t *testing.T) {
	mine := newKey(t)
	exit := newComputer(t, "exit", mine, atExit)
	p := newPhoneWith(t, mine, func(k key) string { return "private_key=" + k.private + "\n" + exit.asPeer() })
	exit.begins(t, mine, atExit, port(t, p))
	select {
	case <-p.got:
	case <-time.After(soon):
		t.Error("nothing arrives at the phone")
	}
}

// begins: something comes for the phone, and the computer has no connection for it yet.
func (c *computer) begins(t testing.TB, phone key, address, port string) {
	t.Helper()
	if err := c.dev.IpcSet("public_key=" + phone.public + "\nendpoint=127.0.0.1:" + port + "\n"); err != nil {
		t.Fatal(err)
	}
	go func() {
		c.tun.Outbound <- tuntest.Ping(netip.MustParseAddr(address), netip.MustParseAddr("1.1.1.1"))
	}()
}
