package computer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	nl "github.com/mdlayher/netlink"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
)

// linux is Linux. Nothing that belongs to the person is changed: the rules, the table of routes and the table of the
// firewall are our own. What the system can take back when this process ends, in whatever way, hangs on it:
//
//   - The card of the tunnel goes, and with it our default route: the rules lead on to the table that was there before.
//   - The table of the firewall has this process as its owner. Nobody else can empty it, and it goes with the process.
//   - systemd-resolved forgets the name servers of a card that has gone.
//   - Our rules stay, and where there is no systemd-resolved our /etc/resolv.conf. Both are known by what they are, without
//     a file of ours, and the next start puts them back before anything else; so does systemd at once (ExecStopPost).
type linux struct {
	fire   firewall
	names  namesIn
	seats  seats
	isLeft bool
	// isContainer: it is a container and not a computer (container_linux.go).
	isContainer bool
}

// namesIn is what makes all programs ask the name servers in the tunnel. Its words are those of system.
type namesIn interface {
	take(card int) error
	hold(card int) bool
	release() error
	back() error // what release could not put back
}

func thisSystem(string) (system, error) {
	// An earlier run may have left something: the first release looks.
	names := namesAt("/etc/resolv.conf", anotherVPN)
	return &linux{names: &names, isLeft: true}, nil
}

const (
	tunnels = "iogrid-vpn"  // the cards of our tunnels begin so
	exits   = "iogrid-tun0" // the one of ioGrid's program, for those who go out here (daemon/crates/routing)

	// mark is on everything that goes out at the card of the computer all the same. Small, because others use single bits
	// further up (Kubernetes, Cilium, Tailscale). The same number says that a rule is ours.
	mark = 105
	// Our table of routes, and the numbers of our rules. They come before those of other VPNs (Tailscale: from 5210).
	table     = 26983
	first     = 5200
	backIn    = first + 3
	intoOurs  = first + 8
	pastOurs  = first + 9
	groupsDir = "/sys/fs/cgroup/"

	noAddress6 = 1 // IN6_ADDR_GEN_MODE_NONE

	// returned is the type of service of a packet that comes back to our address in the tunnel, but at the card. Nobody
	// uses it. The firewall sets it for the question that rp_filter asks.
	returned = 0x04
)

// The account under which the program of ioGrid works as a service of the system (installer/install.sh).
const provider = "iogrid"

// The firewall knows that program by its service. As the one of a person it has the account of that person, its programs of
// customers are started by root, and the number of its own account is that of many a container too (999).
var providerGroups = []string{
	"system.slice/iogridd.service",
	"system.slice/iogrid-programs.service",
	"user.slice/user-*.slice/user@*.service/app.slice/iogridd.service",
}

// These stay with the network that the computer is in, like local.
var local6 = []string{"fc00::/7", "fe80::/10", "ff00::/8"}

// anywhere6 stands for the whole internet over IPv6, when the system is asked where that is.
var anywhere6 = netip.MustParseAddr("2606:4700:4700::1111")

// card asks the system where it sends what has our mark: the way that there is without our rules.
func (l *linux) card() (card, error) {
	for _, to := range []netip.Addr{nameServers[0], anywhere6} {
		r, err := wayTo(to, netlink.RouteGetOptions{Mark: mark})
		if err != nil {
			continue
		}
		i, err := net.InterfaceByIndex(r.LinkIndex)
		if err != nil {
			return card{}, err
		}
		c := card{name: i.Name, index: i.Index}
		if router, ok := netip.AddrFromSlice(r.Gw); ok {
			c.router = router.Unmap()
		}
		return c, nil
	}
	return card{}, errNoCard
}

func wayTo(to netip.Addr, how netlink.RouteGetOptions) (netlink.Route, error) {
	r, err := netlink.RouteGetWithOptions(to.AsSlice(), &how)
	if err == nil && len(r) == 0 {
		err = unix.ENETUNREACH
	}
	if err != nil {
		return netlink.Route{}, err
	}
	return r[0], nil
}

func (l *linux) tie(c card) control {
	return func(_, _ string, s syscall.RawConn) error {
		var err error
		out := s.Control(func(fd uintptr) {
			err = errors.Join(unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, mark), unix.BindToDevice(int(fd), c.name))
		})
		return errors.Join(out, err)
	}
}

func (l *linux) tunnel(own netip.Addr, _ int) (tun.Device, error) {
	// Before anything is asked at the other end: through another VPN it would answer, or keep the person waiting.
	c, err := l.card()
	if err != nil {
		return nil, errors.Join(Offline, err)
	}
	if err := l.noOther(c); err != nil {
		return nil, err
	}
	l.isLeft = true
	// From the moment it has an address, whoever is at the other end could knock at this computer.
	if err := l.fire.shut(own); err != nil {
		return nil, err
	}
	t, err := tun.CreateTUN(tunnels+"%d", mtu)
	if err != nil {
		return nil, err
	}
	name, err := t.Name()
	var link netlink.Link
	if err == nil {
		link, err = netlink.LinkByName(name)
	}
	if err == nil {
		_ = netlink.LinkSetIP6AddrGenMode(link, noAddress6) // there may be no IPv6 at all
		err = errors.Join(netlink.AddrAdd(link, &netlink.Addr{IPNet: network(netip.PrefixFrom(own, own.BitLen()))}), netlink.LinkSetUp(link))
	}
	if err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

// wants is everything that the system is told for these routes, in the order in which it is told.
type wants struct {
	fire   closed
	routes []netlink.Route
	rules  []netlink.Rule
	tunnel int // its card
}

func (l *linux) wants(r routes) (wants, error) {
	t, err := net.InterfaceByName(r.tunnel)
	if err != nil {
		return wants{}, err
	}
	links, err := netlink.LinkList()
	if err != nil {
		return wants{}, err
	}
	outside, inside := sides(links, r.card.index)
	w := wants{tunnel: t.Index, fire: closed{own: r.own, outside: outside, inside: inside, account: -1, groups: groups(groupsDir)}}
	account := -1
	if l.isContainer {
		outside, w.fire = cards(links), closed{own: r.own, isContainer: true}
	} else if u, err := user.Lookup(provider); err == nil {
		if account, err = strconv.Atoi(u.Uid); err != nil {
			return wants{}, err
		}
	}
	if _, err := os.Stat(groupsDir + "system.slice"); err != nil && !l.isContainer {
		w.fire.account = account
	}
	from, err := ownAddresses(outside)
	if err != nil {
		return wants{}, err
	}
	w.routes, w.rules = ways(r, t.Index, account, from)
	if l.isContainer {
		w.rules = append(w.rules, askIn())
	}
	return w, nil
}

// ways are the routes of our table, and the rules that lead into it.
func ways(r routes, tunnel, account int, from []netip.Prefix) (routes []netlink.Route, rules []netlink.Rule) {
	add := func(family int, to string, kind, card int) {
		route := netlink.Route{Family: family, Dst: network(netip.MustParsePrefix(to)), Type: kind, LinkIndex: card, Table: table, Protocol: mark}
		if card != 0 {
			route.Scope, route.Src = netlink.SCOPE_LINK, r.own.AsSlice()
		}
		routes = append(routes, route)
	}
	rule := func(family, number, kind int, more func(*netlink.Rule)) {
		n := netlink.NewRule()
		n.Family, n.Priority, n.Protocol, n.Table = family, number, mark, 0
		if kind == unix.FR_ACT_GOTO {
			n.Goto = pastOurs
		} else {
			n.Type = uint8(kind)
		}
		if more != nil {
			more(n)
		}
		rules = append(rules, *n)
	}
	// Our table has no answer for the local network ("throw"): then the system goes on with the rules after ours, as
	// without us.
	for _, to := range local {
		add(netlink.FAMILY_V4, to, unix.RTN_THROW, 0)
	}
	add(netlink.FAMILY_V4, "0.0.0.0/0", unix.RTN_UNICAST, tunnel)
	families := []int{netlink.FAMILY_V4}
	if hasSix() {
		families = append(families, netlink.FAMILY_V6)
		for _, to := range local6 {
			add(netlink.FAMILY_V6, to, unix.RTN_THROW, 0)
		}
		// IPv6 has no way through the tunnel: a program hears that at once, and takes IPv4.
		add(netlink.FAMILY_V6, "::/0", unix.RTN_UNREACHABLE, 0)
	}
	for _, family := range families {
		// What these fit jumps over our table. The rule at the end is where they land, so it is the first one there.
		rule(family, pastOurs, unix.FR_ACT_NOP, nil)
		rule(family, first, unix.FR_ACT_GOTO, func(n *netlink.Rule) { n.Mark = mark })
		if account >= 0 { // it has the address of the card from the start, and so its UDP keeps its port
			rule(family, first+1, unix.FR_ACT_GOTO, func(n *netlink.Rule) { n.UIDRange = netlink.NewRuleUIDRange(uint32(account), uint32(account)) })
		}
		// Connections from before have the address of the card. They end there, in the firewall, and the program hears it.
		// Many systems also throw away what comes in at a card that the answer would not go out at (rp_filter): with these
		// rules the answer does.
		for _, p := range from {
			if (family == netlink.FAMILY_V4) == p.Addr().Is4() {
				rule(family, first+5, unix.FR_ACT_GOTO, func(n *netlink.Rule) { n.Src = network(p) })
			}
		}
		if family == netlink.FAMILY_V4 { // what ioGrid's program of a person sends began with our address (firewall_linux.go)
			rule(family, backIn, unix.FR_ACT_GOTO, func(n *netlink.Rule) { n.Src, n.Tos = network(netip.PrefixFrom(r.own, 32)), returned })
			// Our address is in the range that ioGrid's program gives to those who go out here, and that one is in from.
			rule(family, first+4, unix.FR_ACT_TO_TBL, func(n *netlink.Rule) { n.Src, n.Table = network(netip.PrefixFrom(r.own, 32)), table })
		}
		rule(family, intoOurs, unix.FR_ACT_TO_TBL, func(n *netlink.Rule) { n.Table = table })
	}
	return routes, rules
}

// sides tells the cards behind which another network begins from those that end inside this computer: containers, virtual
// machines, other tunnels. What is not known is outside.
func sides(links []netlink.Link, card int) (outside []int, inside []string) {
	isOut := map[int]bool{card: true}
	for _, l := range links {
		switch a := l.Attrs(); l.Type() {
		case "bridge", "veth", "dummy", "tun", "tuntap", "wireguard":
		default:
			if a.Flags&net.FlagLoopback == 0 {
				isOut[a.Index] = true
			}
		}
	}
	// A bridge over the card of the computer leads outside as well.
	for range links {
		for _, l := range links {
			if a := l.Attrs(); isOut[a.Index] && a.MasterIndex != 0 {
				isOut[a.MasterIndex] = true
			}
		}
	}
	for _, l := range links {
		if a := l.Attrs(); isOut[a.Index] {
			outside = append(outside, a.Index)
		} else if !strings.HasPrefix(a.Name, tunnels) {
			inside = append(inside, a.Name)
		}
	}
	slices.Sort(outside)
	slices.Sort(inside)
	return outside, inside
}

// ownAddresses are those of this computer at the cards outside, and those that ioGrid's program gives to others.
func ownAddresses(outside []int) ([]netip.Prefix, error) {
	all, err := netlink.AddrList(nil, netlink.FAMILY_ALL)
	if err != nil {
		return nil, err
	}
	others := -1
	if i, err := net.InterfaceByName(exits); err == nil {
		others = i.Index
	}
	var from []netip.Prefix
	for _, a := range all {
		ip, ok := netip.AddrFromSlice(a.IP)
		if ip = ip.Unmap(); !ok || ip.IsLinkLocalUnicast() {
			continue
		}
		bits := ip.BitLen()
		if a.LinkIndex == others {
			bits, _ = a.Mask.Size()
		} else if !slices.Contains(outside, a.LinkIndex) {
			continue
		}
		from = append(from, netip.PrefixFrom(ip, bits).Masked())
	}
	slices.SortFunc(from, netip.Prefix.Compare)
	return slices.Compact(from), nil
}

// group is a control group of a service, as the firewall knows it.
type group struct {
	level uint32
	id    uint64
}

// groups are those of ioGrid's program that run now. One that starts again has another number.
func groups(dir string) []group {
	var all []group
	for _, pattern := range providerGroups {
		found, _ := filepath.Glob(dir + pattern)
		for _, folder := range found {
			var s unix.Stat_t
			if unix.Stat(folder, &s) == nil {
				all = append(all, group{uint32(strings.Count(pattern, "/") + 1), s.Ino})
			}
		}
	}
	return all
}

func (l *linux) take(r routes) error {
	w, err := l.wants(r)
	if err != nil {
		return err
	}
	if err := l.noOther(r.card); err != nil {
		return err
	}
	l.isLeft = true
	if err := l.fire.put(w.fire); err != nil {
		return fmt.Errorf("the firewall: %w", err)
	}
	if err := putRoutes(w.routes); err != nil {
		return err
	}
	if err := putRules(w.rules); err != nil {
		return err
	}
	if err := l.names.take(w.tunnel); err != nil {
		return fmt.Errorf("the names: %w", err)
	}
	if !leads(r, w.tunnel) {
		return errors.Join(NoWayBeside, errors.New("the routes do not lead into the tunnel"))
	}
	endConnections(r.own)
	return nil
}

// noOther: no other VPN has the way out. One that everything goes into sends its own packets past us by rules of its own. We
// would send them into our tunnel, and that one goes through the other.
func (l *linux) noOther(c card) error {
	link, err := netlink.LinkByIndex(c.index)
	if err != nil || isTunnel(link) && !(l.isContainer && link.Attrs().EncapType == "ether") { // the card that Podman gives a person's container
		return errors.Join(NoWayBeside, errors.New("another VPN has the way out"), err)
	}
	return nil
}

func isTunnel(l netlink.Link) bool {
	return slices.Contains([]string{"tun", "tuntap", "wireguard"}, l.Type())
}

func (l *linux) holds(r routes) bool { return l.amiss(r) == nil }

// amiss says what is not as take made it.
func (l *linux) amiss(r routes) error {
	w, err := l.wants(r)
	if err != nil {
		return err
	}
	routes, err := ourRoutes()
	if err != nil {
		return fmt.Errorf("the routes: %w", err)
	}
	rules, err := ourRules()
	if err != nil {
		return fmt.Errorf("the rules: %w", err)
	}
	if err := l.fire.stands(); err != nil {
		return fmt.Errorf("the firewall: %w", err)
	}
	switch {
	case !reflect.DeepEqual(w.fire, l.fire.has):
		return fmt.Errorf("the firewall is for %+v, and it should be %+v", l.fire.has, w.fire)
	case !l.names.hold(w.tunnel):
		return errors.New("the names do not go into the tunnel")
	case !isSame(routes, w.routes, keyOfRoute):
		return fmt.Errorf("the routes are %v, and should be %v", routes, w.routes)
	case !isSame(rules, w.rules, keyOfRule):
		return fmt.Errorf("the rules are %v, and should be %v", rules, w.rules)
	case !leads(r, w.tunnel):
		return errors.New("the routes do not lead into the tunnel")
	}
	return nil
}

// leads: the system itself says that the internet is in the tunnel, and nowhere over IPv6.
func leads(r routes, tunnel int) bool {
	way, err := wayTo(nameServers[0], netlink.RouteGetOptions{})
	if err != nil || way.LinkIndex != tunnel || !way.Src.Equal(r.own.AsSlice()) {
		return false
	}
	// A connection asks once more when it has its address.
	if way, err = wayTo(nameServers[0], netlink.RouteGetOptions{SrcAddr: r.own.AsSlice()}); err != nil || way.LinkIndex != tunnel {
		return false
	}
	_, err = wayTo(anywhere6, netlink.RouteGetOptions{})
	return err != nil
}

// putRoutes fills our table. The default route of the next tunnel comes into the place of the one before, in one step.
func putRoutes(want []netlink.Route) error {
	there, err := ourRoutes()
	if err != nil {
		return err
	}
	for _, r := range want {
		if slices.ContainsFunc(there, func(t netlink.Route) bool { return keyOfRoute(t) == keyOfRoute(r) }) {
			continue
		}
		if err := netlink.RouteReplace(&r); err != nil {
			return fmt.Errorf("the route %s: %w", r.Dst, err)
		}
	}
	return nil
}

// putRules adds what is missing, in the order of want, and then takes away what is not wanted any more.
func putRules(want []netlink.Rule) error {
	there, err := ourRules()
	if err != nil {
		return err
	}
	for _, r := range want {
		if slices.ContainsFunc(there, func(t netlink.Rule) bool { return keyOfRule(t) == keyOfRule(r) }) {
			continue
		}
		if err := netlink.RuleAdd(&r); err != nil {
			return fmt.Errorf("the rule %d: %w", r.Priority, err)
		}
	}
	for _, t := range there {
		if slices.ContainsFunc(want, func(r netlink.Rule) bool { return keyOfRule(t) == keyOfRule(r) }) {
			continue
		}
		if err := netlink.RuleDel(&t); err != nil && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("the rule %d before: %w", t.Priority, err)
		}
	}
	return nil
}

// ourRules are those with our number on them, the one into our table first.
func ourRules() ([]netlink.Rule, error) {
	all, err := netlink.RuleList(netlink.FAMILY_ALL)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(r netlink.Rule) bool {
		return r.Protocol != mark || r.Priority < first || r.Priority > pastOurs
	})
	slices.SortStableFunc(all, func(a, b netlink.Rule) int {
		if (a.Priority == intoOurs) != (b.Priority == intoOurs) {
			if a.Priority == intoOurs {
				return -1
			}
			return 1
		}
		return a.Priority - b.Priority
	})
	return all, nil
}

func ourRoutes() ([]netlink.Route, error) {
	return netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{Table: table}, netlink.RT_FILTER_TABLE)
}

func keyOfRule(r netlink.Rule) string {
	return fmt.Sprint(r.Family, r.Priority, r.Table, r.Mark, r.Goto, r.Src, r.Tos, r.UIDRange)
}

func keyOfRoute(r netlink.Route) string {
	if r.Type != unix.RTN_UNICAST {
		r.LinkIndex, r.Src = 0, nil
	}
	return fmt.Sprint(r.Family, r.Dst, r.Type, r.LinkIndex, r.Src)
}

func isSame[T any](a, b []T, key func(T) string) bool {
	keys := func(all []T) []string {
		var s []string
		for _, one := range all {
			s = append(s, key(one))
		}
		slices.Sort(s)
		return s
	}
	return slices.Equal(keys(a), keys(b))
}

func (l *linux) release() error {
	if l.isContainer {
		return l.seal()
	}
	if !l.isLeft {
		return l.names.back()
	}
	// All of it, whatever of it goes wrong: each part that stays would keep the person off the internet.
	err := errors.Join(putRules(nil), l.names.release(), clear())
	endConnections(netip.Addr{}) // while the firewall is closed: nobody sees at the card where they went
	err = errors.Join(err, l.fire.open())
	l.isLeft = err != nil
	return err
}

// endConnections ends those over TCP that went into a tunnel of ours before the one with this address. Nobody answers them
// any more, and a program would wait for minutes before it begins a new one. Where the system cannot do that, they wait.
func endConnections(but netip.Addr) {
	links, err := net.Interfaces()
	if err != nil {
		return
	}
	stay := []netip.Addr{but}
	for _, l := range links {
		if strings.HasPrefix(l.Name, tunnels) {
			continue
		}
		there, _ := l.Addrs()
		for _, a := range there {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				stay = append(stay, p.Addr())
			}
		}
	}
	for _, family := range []uint8{unix.AF_INET, unix.AF_INET6} { // a socket for IPv6 can have a connection over IPv4
		all, _ := netlink.SocketDiagTCP(family)
		for _, s := range all {
			from, _ := netip.AddrFromSlice(s.ID.Source)
			if from = from.Unmap(); inTheTunnel.Contains(from) && !slices.Contains(stay, from) {
				_ = netlink.SocketDestroy(&net.TCPAddr{IP: s.ID.Source, Port: int(s.ID.SourcePort)},
					&net.TCPAddr{IP: s.ID.Destination, Port: int(s.ID.DestinationPort)})
			}
		}
	}
}

// clear empties our table of routes.
func clear() error {
	all, err := ourRoutes()
	for _, r := range all {
		if e := netlink.RouteDel(&r); e != nil && !errors.Is(e, unix.ESRCH) {
			err = errors.Join(err, e)
		}
	}
	return err
}

func (l *linux) changes(ctx context.Context) <-chan struct{} {
	said := make(chan struct{}, 1)
	say := func() {
		select {
		case said <- struct{}{}:
		default:
		}
	}
	of := uint32(0)
	for _, group := range []int{unix.RTNLGRP_LINK, unix.RTNLGRP_IPV4_IFADDR, unix.RTNLGRP_IPV4_ROUTE, unix.RTNLGRP_IPV4_RULE,
		unix.RTNLGRP_IPV6_IFADDR, unix.RTNLGRP_IPV6_ROUTE, unix.RTNLGRP_IPV6_RULE} {
		of |= 1 << (group - 1)
	}
	// The engine looks every few seconds too, so neither of the two is needed.
	if c, err := nl.Dial(unix.NETLINK_ROUTE, &nl.Config{Groups: of}); err == nil {
		context.AfterFunc(ctx, func() { _ = c.Close() })
		go func() {
			for ctx.Err() == nil {
				if _, err := c.Receive(); err != nil && !errors.Is(err, unix.ENOBUFS) {
					return
				}
				// They come in heaps, and the network needs a moment.
				time.Sleep(time.Second)
				say()
			}
		}()
	}
	go watchGroups(ctx, groupsDir, say)
	return said
}

// watchGroups says when a service of ioGrid's program has started: until the firewall knows its new number, it would go
// into the tunnel like everything else.
func watchGroups(ctx context.Context, dir string, say func()) {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return
	}
	f := os.NewFile(uintptr(fd), "inotify")
	defer func() { _ = f.Close() }()
	defer context.AfterFunc(ctx, func() { _ = f.Close() })()
	known := groups(dir)
	for b := make([]byte, 4096); ; {
		for _, pattern := range providerGroups {
			for folder := filepath.Dir(pattern); folder != "."; folder = filepath.Dir(folder) {
				found, _ := filepath.Glob(dir + folder)
				for _, one := range found {
					_, _ = unix.InotifyAddWatch(fd, one, unix.IN_CREATE|unix.IN_ONLYDIR) // the same one again changes nothing
				}
			}
		}
		if now := groups(dir); !slices.Equal(now, known) {
			known = now
			say()
		}
		if _, err := f.Read(b); err != nil {
			return
		}
	}
}

func (l *linux) boot() string {
	id, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(id))
}

func (l *linux) zone() (name, list string) {
	link, _ := os.Readlink("/etc/localtime")
	_, name, _ = strings.Cut(link, "zoneinfo/")
	if name == "" { // Alpine and others have a copy there
		text, _ := os.ReadFile("/etc/timezone")
		name = strings.TrimSpace(string(text))
	}
	return name, "/usr/share/zoneinfo/zone.tab"
}

// hasSix: the system can do IPv6 at all.
func hasSix() bool {
	_, err := os.Stat("/proc/net/if_inet6")
	return err == nil
}

func network(p netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}
