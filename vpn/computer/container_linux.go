package computer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

// A container on Linux whose network others use (docs/adr/0037-the-vpn-as-a-container.md). Its firewall is closed before
// the first tunnel and after the last one, and its rules belong to nobody: they stay when this process ends, in whatever way.

const (
	// question is on those for a name. It sends them into our table, whatever address they begin with.
	question = mark + 1
	asked2   = first + 2
)

var (
	loopback = netip.MustParsePrefix("127.0.0.0/8")
	// dockers is where Docker answers in a network of its own. It asks from the computer, past the tunnel.
	dockers = netip.MustParsePrefix("127.0.0.11/32")
)

// contained is the firewall of a container. Whoever uses this network is in the container too, so nothing passes through it.
func (c closed) contained() []chain {
	marked, asks := is(expr.MetaKeyMARK, word(mark)), is(expr.MetaKeyMARK, word(question))
	shut := c.card(drop)
	if c.own.IsValid() {
		shut = append(c.past(), shut...)
	} else {
		shut = append([]rule{then(to(tunnels), drop)}, shut...)
	}
	all := []chain{
		refusing(),
		{nftables.Chain{Name: "card"}, c.card(refused)},
		base("in", filter, nftables.ChainHookInput, 0, c.in()...),
		base("forward", filter, nftables.ChainHookForward, 0, drop),
		// For a question the system looks for the way once more after this, so here it is not known yet.
		base("out", filter, nftables.ChainHookOutput, 0, then(marked, accept), then(asks, accept), then(daddr(dockers), refused),
			rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "card"}}),
		// Here every way is known. What does not know better has heard "no" above already.
		base("past", filter, nftables.ChainHookPostrouting, *nftables.ChainPriorityConntrackHelper, append([]rule{then(marked, accept)}, shut...)...),
	}
	if !c.own.IsValid() {
		return all
	}
	marks := []rule{then(marked, accept)}
	for _, proto := range []byte{unix.IPPROTO_UDP, unix.IPPROTO_TCP} {
		marks = append(marks, then(v4, port(proto, 2, 53), daddr(dockers), setMark(question), accept))
	}
	marks = append(marks, then(v4, daddr(loopback), accept)) // a name server beside us
	for _, proto := range []byte{unix.IPPROTO_UDP, unix.IPPROTO_TCP} {
		marks = append(marks, then(v4, port(proto, 2, 53), setMark(question)))
	}
	return append(all,
		base("mark", route, nftables.ChainHookOutput, *nftables.ChainPriorityMangle, marks...),
		// Before Docker's own rules, which are at the usual place.
		base("names", nat, nftables.ChainHookOutput, *nftables.ChainPriorityNATDest-1, then(asks, rule{
			&expr.Immediate{Register: 1, Data: nameServers[0].AsSlice()},
			&expr.NAT{Type: expr.NATTypeDestNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1},
		})),
		c.address())
}

// askIn is the rule of the routes for questions.
func askIn() netlink.Rule {
	r := netlink.NewRule()
	r.Family, r.Priority, r.Protocol, r.Table, r.Mark, r.Type = netlink.FAMILY_V4, asked2, mark, table, question, unix.FR_ACT_TO_TBL
	return *r
}

// cards are all that lead out of the container.
func cards(links []netlink.Link) (outside []int) {
	for _, l := range links {
		if a := l.Attrs(); a.Flags&net.FlagLoopback == 0 && !strings.HasPrefix(a.Name, tunnels) {
			outside = append(outside, a.Index)
		}
	}
	slices.Sort(outside)
	return outside
}

// redirected: the names go into the tunnel by the firewall. The files of a container belong to Docker, and another container
// has its own.
type redirected struct{}

func (redirected) hold(int) bool  { return true }
func (redirected) release() error { return nil }
func (redirected) back() error    { return nil }

// take: an answer comes at the tunnel for somebody who has asked from another address here, from 127.0.0.1 too. The system
// throws that away by itself. The files for these two cannot be written in a container, but the card can be told.
func (redirected) take(card int) error {
	const conf, rpFilter, loose, routeLocalnet, yes = 1, 8, 2, 26, 1 // IFLA_INET_CONF, and the numbers in linux/ip.h
	about := nl.NewIfInfomsg(unix.AF_UNSPEC)
	about.Index = int32(card)
	spec := nl.NewRtAttr(unix.IFLA_AF_SPEC, nil)
	settings := spec.AddRtAttr(unix.AF_INET, nil).AddRtAttr(conf, nil)
	settings.AddRtAttr(rpFilter, nl.Uint32Attr(loose))
	settings.AddRtAttr(routeLocalnet, nl.Uint32Attr(yes))
	ask := nl.NewNetlinkRequest(unix.RTM_SETLINK, unix.NLM_F_ACK)
	ask.AddData(about)
	ask.AddData(spec)
	_, err := ask.Execute(unix.NETLINK_ROUTE, 0)
	return err
}

// seal closes everything but the way home, and takes back what the tunnel needed.
func (l *linux) seal() error {
	if !l.isLeft && l.fire.stands() == nil {
		return nil
	}
	l.fire.next = netip.Addr{}
	err := l.fire.put(closed{isContainer: true})
	if err != nil { // what we speak over may be broken
		_ = l.fire.open()
		err = l.fire.put(closed{isContainer: true})
	}
	err = errors.Join(err, putRules(nil), clear())
	endConnections(netip.Addr{})
	l.isLeft = err != nil
	return err
}

func thisContainer() (*linux, error) {
	// The system shows this one only in the network that it has started with.
	if _, err := os.Stat("/proc/sys/net/core/netdev_max_backlog"); err == nil {
		return nil, errors.New("this container has the network of the computer, and the VPN would close that. Take --network host out of the command")
	}
	if err := takeRight(); err != nil {
		return nil, err
	}
	if f, err := os.OpenFile("/dev/net/tun", os.O_RDWR, 0); err != nil {
		return nil, errors.New("the command needs --device /dev/net/tun, for the tunnel")
	} else if err := f.Close(); err != nil {
		return nil, err
	}
	l := &linux{fire: firewall{stays: true}, names: redirected{}, isLeft: true, isContainer: true}
	if err := l.seal(); err != nil {
		return nil, fmt.Errorf("the container could not be closed, so the VPN does not start: %w", err)
	}
	// Our own questions go past the firewall, as far as somebody answers them there.
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{Control: marking}).DialContext(ctx, network, address)
	}}
	return l, nil
}

func marking(_, _ string, s syscall.RawConn) error {
	var err error
	out := s.Control(func(fd uintptr) { err = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, mark) })
	return errors.Join(out, err)
}

// NetAdmin is the one right that the VPN needs: to manage a network, here the one of the container.
const NetAdmin = unix.CAP_NET_ADMIN

// takeRight takes it, on all threads. The file of the image says that the program may have it and not that it has: a program
// that must get a right does not start at all where it is not given, and nobody would read why.
func takeRight() error {
	who := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var has [2]unix.CapUserData
	if err := unix.Capget(&who, &has[0]); err != nil {
		return err
	}
	if has[0].Permitted&(1<<NetAdmin) == 0 {
		return errors.New("the command needs --cap-add NET_ADMIN, and no no-new-privileges: that is how the VPN manages the network of this container")
	}
	if has[0].Effective&(1<<NetAdmin) != 0 {
		return nil
	}
	has[0].Effective |= 1 << NetAdmin
	_, _, no := syscall.AllThreadsSyscall(unix.SYS_CAPSET, uintptr(unsafe.Pointer(&who)), uintptr(unsafe.Pointer(&has[0])), 0)
	if no != 0 {
		return fmt.Errorf("the right NET_ADMIN: %w", no)
	}
	return nil
}

// Seal closes this container, and says why where that cannot be.
func Seal() error {
	l, err := thisContainer()
	if err != nil {
		return err
	}
	return l.fire.open()
}

// Contained is the VPN of this container. Place is the one in the command that has made it.
func Contained(server, folder, version, place string, out *log.Logger) (*Engine, error) {
	l, err := thisContainer()
	if err != nil {
		return nil, err
	}
	e, err := newEngine(l, server, folder, version, out)
	if err != nil {
		return nil, err
	}
	e.contain(place)
	return e, nil
}

// Past is a way to the web beside the tunnel, which is there without one too.
func Past() *http.Client {
	reach := newServer("", dialer(&linux{isContainer: true})).reach
	return &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{DialContext: reach, ForceAttemptHTTP2: true,
		DisableKeepAlives: true, TLSHandshakeTimeout: 15 * time.Second}}
}
