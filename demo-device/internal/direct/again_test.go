package direct

import (
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"

	"github.com/iogrid/iogrid/demo-device/internal/visitor"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

type offered struct {
	T, Ufrag string
	Try      int
	GoesOn   int `json:"goes_on"`
}

// offers are those of the machine, the newest last.
func (d *demo) offers() (all []offered) {
	d.phone.note(func() {
		for _, s := range d.phone.said {
			var o offered
			if json.Unmarshal([]byte(s), &o) == nil && o.T == "offer" {
				all = append(all, o)
			}
		}
	})
	return all
}

func (d *demo) now(want Way) {
	d.Helper()
	d.phone.has(d.T, "the next way", func() bool { return d.phone.ways[len(d.phone.ways)-1] == want })
}

// He walks out of his Wi-Fi: the way is gone, and so is his socket. The two ends know each other and go on over another way, while the
// relay brings the picture.
func TestDirect_GoesOn(t *testing.T) {
	d := begun(t)
	d.direct()
	see := func(number int) {
		t.Helper()
		d.ways.Show(picture(true, 3000, number))
		select {
		case p := <-d.him.Pictures:
			if !p.Key {
				t.Error("it begins with a key frame")
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("picture %d has not come", number)
		}
	}
	hand := func(raw string, counts bool) {
		t.Helper()
		var before int
		d.phone.note(func() { before = len(d.phone.did) })
		if err := d.him.Hand(raw); err != nil {
			t.Fatal(err)
		}
		if counts {
			d.phone.has(t, raw, func() bool { return len(d.phone.did) == before+1 })
			return
		}
		time.Sleep(100 * time.Millisecond)
		d.phone.note(func() {
			if len(d.phone.did) != before {
				t.Errorf("%s counts", raw)
			}
		})
	}
	see(1)
	hand(`{"t":"key","key":"tab","n":1}`, true)

	d.relay(`{"t":"gone"}`)
	d.now(Relay)
	hand(`{"t":"key","key":"tab","n":2}`, false)

	d.him.Again(2, 1, nil)
	d.now(Both)
	hand(`{"t":"key","key":"tab","n":1,"try":1}`, false) // it was on its way for long
	hand(`{"t":"key","key":"tab","n":1,"try":2}`, true)
	see(2)
	d.him.Sees()
	d.now(Direct)

	// And twice in a row, before he has answered.
	d.him.GivesUp()
	d.now(Relay)
	d.deaf.Store(true)
	d.him.Again(3, 1, nil)
	d.phone.has(t, "a third offer", func() bool {
		return slices.ContainsFunc(d.phone.said, func(s string) bool { return strings.Contains(s, `"offer","try":3`) })
	})
	time.Sleep(200 * time.Millisecond)
	d.deaf.Store(false)
	d.him.Again(4, 1, nil)
	d.now(Both)
	see(3)

	all := d.offers()
	if len(all) != 4 || all[0].GoesOn != 0 {
		t.Fatalf("offers %+v", all)
	}
	for i, o := range all[1:] {
		if o.GoesOn != 1 || o.Try != i+2 || (o.Ufrag == all[i].Ufrag) != (o.Try == 4) {
			t.Errorf("offer %d is %+v, after %+v", i+2, o, all[i])
		}
	}
	d.ways.Close()
	d.quiet()
}

// Nobody waits for him for ever, and whoever names a connection that is not there gets a new one.
func TestDirect_GoesOnNoMore(t *testing.T) {
	defer func(d time.Duration) { keepFor = d }(keepFor)
	keepFor = 300 * time.Millisecond
	d := begun(t)
	d.direct()
	d.him.GivesUp()
	d.now(Relay)
	rests := d.ways.rests
	select {
	case <-rests:
	case <-time.After(5 * time.Second):
		t.Fatal("its end waits for him still")
	}
	d.relay(`{"t":"direct","try":2,"goes_on":1,"stun":[]}`)
	d.phone.has(t, "another offer", func() bool {
		return slices.ContainsFunc(d.phone.said, func(s string) bool { return strings.Contains(s, `"offer","try":2`) })
	})
	if all := d.offers(); all[1].GoesOn != 0 {
		t.Errorf("%+v goes on with nothing", all[1])
	}
	d.ways.Close()
}

// six is a machine that has one address of the open internet with IPv6, and nothing else. In truth all of them are ::1, and a port says
// whose it is.
type six struct {
	transport.Net
	at  netip.Prefix
	who *sync.Map // port: address
}

func (s six) Interfaces() ([]*transport.Interface, error) {
	card := transport.NewInterface(net.Interface{Index: 1, MTU: 1500, Name: "six", Flags: net.FlagUp})
	card.AddAddress(&net.IPNet{IP: s.at.Addr().AsSlice(), Mask: net.CIDRMask(s.at.Bits(), 128)})
	return []*transport.Interface{card}, nil
}

func (s six) ListenUDP(string, *net.UDPAddr) (transport.UDPConn, error) {
	conn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
	if err != nil {
		return nil, err
	}
	s.who.Store(conn.LocalAddr().(*net.UDPAddr).Port, s.at.Addr())
	return sixes{conn, s}, nil
}

type sixes struct {
	*net.UDPConn
	six
}

func (c sixes) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: c.at.Addr().AsSlice(), Port: c.UDPConn.LocalAddr().(*net.UDPAddr).Port}
}

func (c sixes) ReadFrom(b []byte) (int, net.Addr, error) {
	n, from, err := c.ReadFromUDP(b)
	if err != nil {
		return n, nil, err
	}
	who, ok := c.who.Load(from.Port)
	if !ok {
		return n, from, nil
	}
	return n, &net.UDPAddr{IP: who.(netip.Addr).AsSlice(), Port: from.Port}, nil
}

func (c sixes) WriteTo(b []byte, to net.Addr) (int, error) {
	at := to.(*net.UDPAddr)
	if who, ok := c.who.Load(at.Port); !ok || who.(netip.Addr) != at.AddrPort().Addr() {
		return len(b), nil // nobody is there
	}
	return c.WriteToUDP(b, &net.UDPAddr{IP: net.IPv6loopback, Port: at.Port})
}

// With IPv6 each end has an address of the open internet. So they reach each other without a server, also when both are at one home: there
// the machine does not knock, and answers.
func TestDirect_IPv6(t *testing.T) {
	conn, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skip("this machine has no IPv6")
	}
	_ = conn.Close()
	real, err := stdnet.NewNet()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { Network, visitor.Network, wire.InnerToo = nil, nil, true }()
	wire.InnerToo = false
	for name, his := range map[string]string{"two homes": "2001:db8:2::1/64", "one home": "2001:db8:1::2/64"} {
		t.Run(name, func(t *testing.T) {
			var who sync.Map
			Network, visitor.Network = six{real, netip.MustParsePrefix("2001:db8:1::1/64"), &who}, six{real, netip.MustParsePrefix(his), &who}
			d := begun(t)
			d.direct()
			d.ways.Show(picture(true, 3000, 1))
			select {
			case <-d.him.Pictures:
			case <-time.After(5 * time.Second):
				t.Error("no picture has come")
			}
			d.ways.Close()
		})
	}
}
