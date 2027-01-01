package computer

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// dockersNames is what Docker does in a network of its own: whoever asks 127.0.0.11 gets to a server of Docker at another port,
// and that one asks from the computer. It says what has been asked there.
func dockersNames(t *testing.T) (asked chan string) {
	t.Helper()
	asked = make(chan string, 10)
	l, err := net.ListenPacket("udp4", "127.0.0.11:40053")
	ok(t, err)
	go func() {
		for b := make([]byte, 100); ; {
			n, from, err := l.ReadFrom(b)
			if err != nil {
				return
			}
			asked <- string(b[:n])
			_, _ = l.WriteTo([]byte("docker"), from)
		}
	}()
	c, err := nftables.New()
	ok(t, err)
	table := c.AddTable(&nftables.Table{Name: "docker", Family: nftables.TableFamilyINet})
	out := base("out", nat, nftables.ChainHookOutput, *nftables.ChainPriorityNATDest).Chain
	out.Table = table
	c.AddRule(&nftables.Rule{Table: table, Chain: c.AddChain(&out), Exprs: then(v4, port(unix.IPPROTO_UDP, 2, 53), daddr(dockers), rule{
		&expr.Immediate{Register: 1, Data: []byte{127, 0, 0, 11}},
		&expr.Immediate{Register: 2, Data: []byte{40053 >> 8, 40053 & 0xff}},
		&expr.NAT{Type: expr.NATTypeDestNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1, RegProtoMin: 2},
	})})
	ok(t, c.Flush())
	return asked
}

func TestAContainerIsClosedOnLinux(t *testing.T) {
	const server = "198.51.100.8:80" // ours, where the tunnel goes to, and nobody else may
	inItsOwn(t, func(g *ground) {
		asked := dockersNames(t)
		ask := func(to string) (net.Conn, string) {
			c, err := net.Dial("udp", to)
			ok(t, err)
			_, err = c.Write([]byte("names"))
			if err != nil {
				return c, ""
			}
			_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
			b := make([]byte, 100)
			n, _ := c.Read(b)
			return c, string(b[:n])
		}
		if _, got := ask("127.0.0.11:53"); got != "docker" || <-asked != "names" {
			t.Fatal("Docker does not answer here, so this test would prove nothing: ", got)
		}
		if _, got := ask(dns); got != "names" || !g.reaches(site) || !g.reaches(site6) {
			t.Fatal("the internet is not there, so this test would prove nothing")
		}
		old, err := call("tcp", site, nil)
		ok(t, err)

		g.l = &linux{isContainer: true, isLeft: true, fire: firewall{stays: true}, names: redirected{}}
		ok(t, g.l.seal())
		g.at("")
		// past is what has left beside the tunnel, but for what may: our own way, and what is near.
		past := func() []string {
			return slices.DeleteFunc(g.at(""), func(line string) bool {
				return isOfTheNetwork(line) || line == "tcp "+home4+">"+server || line == "tcp "+home4+">"+router+":80"
			})
		}
		closed := func(when string) {
			t.Helper()
			for _, to := range []string{dns, router + ":53", "127.0.0.11:53", "[2001:db8:77::1]:53"} {
				if _, got := ask(to); got != "" {
					t.Errorf("%s: %s answers %q", when, to, got)
				}
			}
			for _, to := range []string{site, site6, "1.1.1.1:853", router + ":853"} {
				if begun := time.Now(); g.reaches(to) || time.Since(begun) > time.Second {
					t.Errorf("%s: %s is there, or a program waits: %s", when, to, time.Since(begun))
				}
			}
			if !g.reaches(router+":80") || !g.reaches("127.0.0.1:80") {
				t.Errorf("%s: what is near is not there", when)
			}
			if c, err := call("tcp", server, g.l.tie(card{name: "eth0"})); err != nil {
				t.Errorf("%s: our own way is closed: %v", when, err)
			} else {
				_ = c.Close()
			}
			if all := past(); len(all) > 0 || len(asked) > 0 {
				t.Errorf("%s: the internet has seen %q, and Docker heard %d questions", when, all, len(asked))
			}
		}
		near, err := net.Listen("tcp", "127.0.0.1:80")
		ok(t, err)
		go answerAll(near)
		closed("before the first tunnel")
		if _, _ = old.Write([]byte("still here?")); ending(old) == nil {
			t.Error("a connection from before goes on")
		}

		f := g.dig("10.66.77.77", 1)
		closed("before the routes")
		g.take(f)
		t.Run("a connection", func(t *testing.T) { _ = f.connects(t).Close() })
		t.Run("names", func(t *testing.T) {
			// Whoever is asked: the question is in the tunnel, and the answer comes from the one that was asked.
			for _, to := range []string{dns, router + ":53", "127.0.0.11:53", "127.0.0.53:53"} {
				isHere := to == "127.0.0.53:53" // somebody's own, beside us
				c, err := net.Dial("udp", to)
				ok(t, err)
				_, _ = c.Write([]byte("names"))
				got := f.comes("udp 10.66.77.77>1.1.1.1:53", 0, time.Second)
				if (got == nil) != isHere {
					t.Errorf("%s in the tunnel: %v", to, got != nil)
				}
				if got == nil {
					continue
				}
				back := netip.AddrPortFrom(f.r.own, header.UDP(got.Payload()).SourcePort())
				if _, err := f.tun.Write([][]byte{append(make([]byte, 16), datagram(netip.MustParseAddrPort("1.1.1.1:53"), back, "here")...)}, 16); err != nil {
					t.Error(err)
				}
				b := make([]byte, 100)
				_ = c.SetReadDeadline(time.Now().Add(time.Second))
				if n, err := c.Read(b); string(b[:n]) != "here" {
					t.Errorf("%s: the answer does not come back: %v", to, err)
				}
			}
			go func() {
				if c, err := call("tcp", "127.0.0.11:53", nil); err == nil {
					_ = c.Close()
				}
			}()
			if f.comes("tcp 10.66.77.77>1.1.1.1:53", header.TCPFlagSyn, time.Second) == nil {
				t.Error("a long question is not in the tunnel")
			}
			if _, got := ask("[2001:db8:77::1]:53"); got != "" {
				t.Error("somebody answers over IPv6: ", got)
			}
		})
		if all := past(); len(all) > 0 || len(asked) > 0 {
			t.Errorf("the internet has seen %q, and Docker heard %d questions", all, len(asked))
		}
		if g.reaches(site6) {
			t.Error("IPv6 goes out")
		}

		// The process ends in whatever way: what it speaks over and its card go at the same moment, and nobody puts anything back.
		ok(t, errors.Join(g.l.fire.line.Close(), f.tun.Close()))
		time.Sleep(100 * time.Millisecond)
		g.at("")
		closed("after a sudden end")
		// The next one.
		g.l = &linux{isContainer: true, isLeft: true, fire: firewall{stays: true}, names: redirected{}}
		ok(t, g.l.seal())
		closed("at the next start")
		f = g.dig("10.66.77.78", 1)
		g.take(f)
		over := f.connects(t)
		_ = f.tun.Close()
		ok(t, g.l.release())
		ended(t, over)
		closed("switched off")
		// Again and again while it is off, and nothing is to do then.
		ok(t, g.l.release())
		if g.l.isLeft {
			t.Error("it does not know that all is done")
		}
		ok(t, g.l.fire.open())
		closed("when it has gone")
	})
}
