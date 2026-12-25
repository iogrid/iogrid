package direct

import (
	"bytes"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5/vnet"

	"github.com/iogrid/iogrid/demo-device/internal/visitor"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// Two homes behind their routers, and a STUN server on the internet between them. The addresses are of the kind that
// is for examples only (RFC 5737).
const (
	server    = "203.0.113.1"
	homeOuter = "198.51.100.7"
	hisOuter  = "192.0.2.9"
)

// answers is a STUN server: it tells whoever asks where he was seen.
func answers(conn net.PacketConn) {
	buf := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		asked := &stun.Message{Raw: slices.Clone(buf[:n])}
		at, ok := from.(*net.UDPAddr)
		if !ok || asked.Decode() != nil {
			continue
		}
		if m, err := stun.Build(asked, stun.BindingSuccess, &stun.XORMappedAddress{IP: at.IP, Port: at.Port}); err == nil {
			_, _ = conn.WriteTo(m.Raw, from)
		}
	}
}

// internet puts the machine behind the router home, and the visitor behind the router his.
func internet(t *testing.T, home, his vnet.NATType) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	wan, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "0.0.0.0/0", LoggerFactory: mute{}})
	must(err)
	outside, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{server}})
	must(err)
	must(wan.AddNet(outside))
	inside := func(outer, cidr, inner string, kind vnet.NATType) *vnet.Net {
		router, err := vnet.NewRouter(&vnet.RouterConfig{StaticIPs: []string{outer}, CIDR: cidr, NATType: &kind, LoggerFactory: mute{}})
		must(err)
		own, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{inner}})
		must(err)
		must(router.AddNet(own))
		must(wan.AddRouter(router))
		return own
	}
	network = inside(homeOuter, "192.168.1.0/24", "192.168.1.10", home)
	visitor.Network = inside(hisOuter, "10.1.0.0/24", "10.1.0.20", his)
	must(wan.Start())
	conn, err := outside.ListenPacket("udp4", server+":3478")
	must(err)
	go answers(conn)
	t.Cleanup(func() {
		_ = conn.Close()
		if err := wan.Stop(); err != nil {
			t.Error(err)
		}
		network, visitor.Network = nil, nil
	})
}

// Which routers let the two find each other. A router gives a socket one port for everybody, or another one for each end
// that it speaks to; and it lets in whoever was spoken to: this port, or any port of the address.
func TestDirect_Routers(t *testing.T) {
	defer func(d time.Duration) { wire.InnerToo, tryFor = true, d }(tryFor)
	wire.InnerToo = false
	var (
		strict = vnet.NATType{MappingBehavior: vnet.EndpointIndependent, FilteringBehavior: vnet.EndpointAddrPortDependent}
		wide   = vnet.NATType{MappingBehavior: vnet.EndpointIndependent, FilteringBehavior: vnet.EndpointAddrDependent}
		open   = vnet.NATType{MappingBehavior: vnet.EndpointIndependent, FilteringBehavior: vnet.EndpointIndependent}
		other  = vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent}
	)
	for _, c := range []struct {
		name      string
		home, his vnet.NATType
		meet      bool
	}{
		{"one port for everybody, on both sides", strict, strict, true},
		{"and the visitor's lets in more", strict, wide, true},
		{"the visitor's gives a new port each time, the home's lets in any port of an address", wide, other, true},
		{"the visitor's gives a new port each time, the home's is open", open, other, true},
		{"the visitor's gives a new port each time, the home's lets in only that port", strict, other, false},
		{"the home's gives a new port each time, the visitor's lets in any port of an address", other, wide, true},
		{"both give a new port each time", other, other, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tryFor = 15 * time.Second
			if !c.meet {
				tryFor = 4 * time.Second
			}
			internet(t, c.home, c.his)
			d := begun(t, server+":3478")
			if c.meet {
				d.direct()
				d.ways.Show(picture(true, 40000, 1))
				select {
				case <-d.him.Pictures:
				case <-time.After(5 * time.Second):
					t.Error("no picture")
				}
				_ = d.him.Hand(`{"t":"key","key":"tab","n":1}`)
				d.phone.has(t, "a key", func() bool { return slices.Equal(d.phone.did, []string{"keytab"}) })
			} else {
				select {
				case <-d.him.Over: // he is told, and is on the relay all the time
				case <-time.After(10 * time.Second):
					t.Error("the try does not end")
				}
				d.why("no way was found")
				d.phone.note(func() {
					if len(d.phone.ways) > 0 {
						t.Errorf("ways %v", d.phone.ways)
					}
				})
			}
			d.ways.Close()
			places := 0
			d.phone.note(func() {
				for _, s := range d.phone.said {
					if strings.Contains(s, "192.168.") {
						t.Errorf("an address inside of the home: %s", s)
					}
					if strings.Contains(s, `"ip":"`+homeOuter+`"`) {
						places++
					}
				}
			})
			if places == 0 {
				t.Errorf("the machine has not said where it is: %q", d.phone.said)
			}
			d.quiet()
		})
	}
}

// Whoever is at the other end has to be the one that the relay has spoken of.
func TestDirect_SomebodyElse(t *testing.T) {
	defer func(d time.Duration) { tryFor = d }(tryFor)
	tryFor = 4 * time.Second
	for name, what := range map[string]string{"another certificate": `"fingerprint":"`, "another password": `"pwd":"`} {
		t.Run(name, func(t *testing.T) {
			d := &demo{T: t, phone: &madeUp{}, between: func(m []byte) []byte {
				if !bytes.Contains(m, []byte(`"t":"answer"`)) {
					return m
				}
				at := bytes.Index(m, []byte(what)) + len(what)
				m = slices.Clone(m)
				if m[at] == 'A' || m[at] == 'a' { // a fingerprint is the same in capitals
					m[at] = 'B'
				} else {
					m[at] = 'A'
				}
				return m
			}}
			d.ways = New(d.phone, d.phone.logf)
			t.Cleanup(d.ways.Close)
			d.meet(1)
			select {
			case <-d.him.Over:
			case <-time.After(10 * time.Second):
				t.Error("the try does not end")
			}
			d.ways.Close()
			d.phone.note(func() {
				if len(d.phone.ways) > 0 || len(d.phone.did) > 0 {
					t.Errorf("ways %v, did %q, log %q", d.phone.ways, d.phone.did, d.phone.log)
				}
			})
		})
	}
}
