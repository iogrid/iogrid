package direct

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/stun/v4"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// A visitor has the password, so he can write another sender on his packets, as often as he likes, and the machine then knocks
// there 25 times each. What he names through the relay is counted; this is, too.
func TestDirect_ManySenders(t *testing.T) {
	const crowd = 100
	p := &madeUp{}
	w := New(p, p.logf)
	defer w.Close()
	relayed := func(raw string) {
		m, err := wire.Read([]byte(raw))
		if err != nil || !w.Relayed(m) {
			t.Fatalf("not taken: %s", raw)
		}
	}
	relayed(`{"t":"direct","try":1,"stun":[]}`)
	var offer struct{ Ufrag, Pwd string }
	var at netip.AddrPort
	p.has(t, "the offer and an address", func() bool {
		for _, s := range p.said {
			var m struct {
				T, Ufrag, Pwd, IP string
				Port              uint16
			}
			_ = json.Unmarshal([]byte(s), &m)
			if m.T == "offer" {
				offer.Ufrag, offer.Pwd = m.Ufrag, m.Pwd
			}
			if ip, err := netip.ParseAddr(m.IP); m.T == "candidate" && err == nil && ip == netip.MustParseAddr("127.0.0.1") {
				at = netip.AddrPortFrom(ip, m.Port)
			}
		}
		return offer.Pwd != "" && at.IsValid()
	})
	const his, pwd = "abcdefgh", "abcdefghijklmnopqrstuv"
	relayed(fmt.Sprintf(`{"t":"answer","try":1,"ufrag":%q,"pwd":%q,"fingerprint":%q}`, his, pwd, strings.Repeat("0A:", 31)+"0A"))

	var knocked, packets atomic.Int32
	for i := range crowd {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 1, byte(i+1))})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		m, err := stun.Build(stun.BindingRequest, stun.TransactionID, stun.NewUsername(offer.Ufrag+":"+his),
			stun.NewShortTermIntegrity(offer.Pwd), stun.Fingerprint)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			buf := make([]byte, 1500)
			for first := true; ; {
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				got := &stun.Message{Raw: append([]byte(nil), buf[:n]...)}
				if got.Decode() == nil && got.Type == stun.BindingRequest {
					if packets.Add(1); first {
						knocked.Add(1)
						first = false
					}
				}
			}
		}()
		for range 2 { // the first one may come before the answer has been taken
			_, _ = conn.WriteToUDPAddrPort(m.Raw, at)
			time.Sleep(5 * time.Millisecond)
		}
	}
	time.Sleep(6 * time.Second)
	t.Logf("%d of %d places were knocked at, with %d packets", knocked.Load(), crowd, packets.Load())
	if n := knocked.Load(); n == 0 || n > senders {
		t.Errorf("the machine knocks at %d places, want 1 to %d", n, senders)
	}
}
