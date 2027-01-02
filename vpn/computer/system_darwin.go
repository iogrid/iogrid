package computer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
)

// mac is macOS. What it changes hangs on this process wherever that is possible, so that the system itself takes it back
// when the process ends, in whatever way:
//
//   - The routes lead to our card, and the card goes with the process. They are more special than the default route of the
//     person, which stays as it is.
//   - The name servers are a temporary entry of a scutil that we hold open. It ends with us, and its entry with it.
//   - Only the rules of the firewall stay, and with them nobody gets out at the card. They have a place of their own, and
//     the next start, which launchd sees to at once, empties it before it does anything else. A file keeps the token.
type mac struct {
	left   string // that file
	isLeft bool
	token  string // pf counts who wants it on
	names  *held
	led    string // the tunnel that the routes lead into
	rules  string // what we have given to the firewall
	stood  string // what it said then that it has of us
}

func thisSystem(folder string) (system, error) {
	// What this program sends from now on has the group, and the firewall knows it by that.
	if err := unix.Setegid(group); err != nil {
		return nil, err
	}
	// An earlier run may have left something: the first release looks.
	return &mac{left: filepath.Join(folder, "firewall"), isLeft: true}, nil
}

// The account under which the program of ioGrid works on this computer (installer/install.sh).
const provider = "_iogrid"

// The group of this service: a number that no group on a Mac has. Every other program of the system stays in the tunnel.
const group = 451451

// Rules under com.apple/ are read by the ones that macOS starts with, so those do not have to be changed.
const anchor = "com.apple/iogrid-vpn"

func (m *mac) card() (card, error) {
	table, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return card{}, err
	}
	all, err := route.ParseRIB(route.RIBTypeRoute, table)
	if err != nil {
		return card{}, err
	}
	var second card
	for _, one := range all {
		r, ok := one.(*route.RouteMessage)
		if !ok || r.Flags&unix.RTF_UP == 0 || !isDefault(r.Addrs) {
			continue
		}
		i, err := net.InterfaceByIndex(r.Index)
		if err != nil {
			continue // it has gone this moment
		}
		c := card{name: i.Name, index: i.Index}
		if router, ok := r.Addrs[unix.RTAX_GATEWAY].(*route.Inet4Addr); ok && r.Flags&unix.RTF_GATEWAY != 0 {
			c.router = netip.AddrFrom4(router.IP)
		}
		// The default route of the whole system. Each card may have one of its own too, for those who ask for the card. In a
		// hotel there may be no other until the person has signed in, and without it nobody would ask for the page.
		if r.Flags&unix.RTF_IFSCOPE == 0 {
			return c, nil
		}
		if second == (card{}) && c.router.IsValid() && isCard(*i) {
			second = c
		}
	}
	if second != (card{}) {
		return second, nil
	}
	return card{}, errNoCard
}

func isDefault(a []route.Addr) bool {
	if len(a) <= unix.RTAX_NETMASK {
		return false
	}
	to, ok := a[unix.RTAX_DST].(*route.Inet4Addr)
	if mask, is := a[unix.RTAX_NETMASK].(*route.Inet4Addr); is && mask.IP != [4]byte{} {
		return false
	}
	return ok && to.IP == [4]byte{}
}

func (m *mac) tie(c card) control {
	return func(network, _ string, s syscall.RawConn) error {
		var err error
		out := s.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, c.index)
			} else {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, c.index)
			}
		})
		return errors.Join(out, err)
	}
}

func (m *mac) tunnel(own netip.Addr, turn int) (tun.Device, error) {
	t, err := tun.CreateTUN("utun", mtu)
	if err != nil {
		return nil, err
	}
	name, err := t.Name()
	if err == nil {
		// From the moment it has an address, whoever is at the other end could knock at this computer.
		err = m.put(m.rules + "block quick on " + name + " all\n")
	}
	if err == nil {
		err = errors.Join(
			run("", "/sbin/ifconfig", name, "inet", own.String(), own.String(), "netmask", "255.255.255.255", "mtu", strconv.Itoa(mtu), "up"),
			// The same as on the iPhone. Two tunnels side by side cannot have the same one.
			run("", "/sbin/ifconfig", name, "inet6", fmt.Sprintf("fd69:6f67:7269:6400::%d", 2+turn%2), "prefixlen", "128"))
	}
	if err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

// lead adds the routes into the tunnel. route complains about what is there already, and leaves it.
func lead(tunnel string, turn int) error {
	var all error
	v4, v6 := parts(turn)
	for _, part := range v4 {
		all = errors.Join(all, run("", "/sbin/route", "-q", "-n", "add", "-inet", part, "-interface", tunnel))
	}
	for _, part := range v6 {
		// IPv6 has no way through the tunnel: a program hears that at once, and takes IPv4.
		all = errors.Join(all, run("", "/sbin/route", "-q", "-n", "add", "-inet6", part, "-interface", tunnel, "-reject"))
	}
	return all
}

// unlead deletes them. route looks at the range alone and not at the card, so it gets only what leads to ours.
func unlead(tunnel string) {
	t, err := net.InterfaceByName(tunnel)
	if err != nil {
		return // they have gone with it
	}
	lines, err := table()
	if err != nil {
		return // they go with it
	}
	v4, v6 := ofCard(lines, t.Index)
	for _, part := range v4 {
		_ = run("", "/sbin/route", "-q", "-n", "delete", "-inet", part, "-interface", tunnel)
	}
	for _, part := range v6 {
		_ = run("", "/sbin/route", "-q", "-n", "delete", "-inet6", part, "-interface", tunnel)
	}
}

func (m *mac) take(r routes) error {
	all, err := cards()
	if err != nil {
		return err
	}
	rules, err := rulesFor(r, all)
	if err != nil {
		return err
	}
	if m.led == "" {
		// Beside another VPN it does not go on. So it looks at that before the cards close, which ends connections.
		if lines, err := table(); err != nil || !isFree(lines, closed(r, all)...) {
			return errors.Join(NoWayBeside, errors.New("somebody else leads some of the internet"), err)
		}
	}
	if m.led != "" && m.led != r.tunnel {
		rules += "block in quick on " + m.led + " all\n" // it is there for a moment longer; holds sees that this can go then
	}
	if err := m.put(rules); err != nil {
		return err
	}
	if m.names != nil && !areNamesThere() {
		m.names.end()
		m.names = nil
	}
	if m.names == nil {
		if m.names, err = holdNames(); err != nil {
			return err
		}
	}
	err = lead(r.tunnel, r.turn) // whether it is right is looked at below
	if m.led != "" && m.led != r.tunnel {
		unlead(m.led)
	}
	m.led = r.tunnel
	if !leads(r, all) {
		return errors.Join(NoWayBeside, errors.New("the routes do not lead into the tunnel"), err)
	}
	return nil
}

func (m *mac) holds(r routes) bool {
	all, err := cards()
	if err != nil {
		return false
	}
	rules, err := rulesFor(r, all)
	if err != nil || rules != m.rules || m.names == nil || !areNamesThere() || !leads(r, all) {
		return false
	}
	stands, err := standing()
	return err == nil && stands == m.stood
}

// cards are all that this computer has, also those that nobody uses now: one that comes up later is closed already.
func cards() ([]net.Interface, error) {
	all, err := net.Interfaces()
	return slices.DeleteFunc(all, func(i net.Interface) bool { return !isCard(i) }), err
}

// isCard: a tunnel of somebody else is none (feth is how some of those look).
func isCard(i net.Interface) bool {
	return i.Flags&net.FlagBroadcast != 0 && !strings.HasPrefix(i.Name, "feth")
}

// leads: what leaves this computer goes into the tunnel, and nobody else has a way for some of it.
func leads(r routes, cards []net.Interface) bool {
	t, err := net.InterfaceByName(r.tunnel)
	if err != nil {
		return false
	}
	lines, err := table()
	return err == nil && stands(lines, r.turn, t.Index, closed(r, cards)...)
}

// closed are the cards at which the firewall lets nothing out. The one that leads to the internet may be somebody else's.
func closed(r routes, cards []net.Interface) []int {
	all := []int{r.card.index}
	for _, c := range cards {
		all = append(all, c.Index)
	}
	return all
}

// table is the one the system goes by. Left out is what belongs to a single card, for those who ask for that card, what
// the system has derived from another line, and what stays inside this computer.
func table() ([]line, error) {
	b, err := route.FetchRIB(unix.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return nil, err
	}
	all, err := route.ParseRIB(route.RIBTypeRoute, b)
	if err != nil {
		return nil, err
	}
	inside, err := net.InterfaceByName("lo0")
	if err != nil {
		return nil, err
	}
	const not = unix.RTF_IFSCOPE | unix.RTF_WASCLONED | unix.RTF_LLINFO
	var lines []line
	for _, one := range all {
		r, ok := one.(*route.RouteMessage)
		if !ok || r.Flags&unix.RTF_UP == 0 || r.Flags&not != 0 || r.Index == inside.Index || len(r.Addrs) <= unix.RTAX_NETMASK {
			continue
		}
		var to netip.Addr
		bits := 0
		switch a := r.Addrs[unix.RTAX_DST].(type) {
		case *route.Inet4Addr:
			to = netip.AddrFrom4(a.IP)
			if mask, ok := r.Addrs[unix.RTAX_NETMASK].(*route.Inet4Addr); ok {
				bits, _ = net.IPMask(mask.IP[:]).Size()
			}
		case *route.Inet6Addr:
			to = netip.AddrFrom16(a.IP)
			if mask, ok := r.Addrs[unix.RTAX_NETMASK].(*route.Inet6Addr); ok {
				bits, _ = net.IPMask(mask.IP[:]).Size()
			}
		default:
			continue
		}
		if r.Flags&unix.RTF_HOST != 0 {
			bits = to.BitLen()
		}
		lines = append(lines, line{netip.PrefixFrom(to, bits).Masked(), r.Index})
	}
	return lines, nil
}

// rulesFor are the rules of the firewall while everything goes into this tunnel. The first that fits counts.
func rulesFor(r routes, cards []net.Interface) (string, error) {
	closed := r.card.name
	for _, c := range cards {
		if c.Name != r.card.name {
			closed += " " + c.Name
		}
	}
	var rules strings.Builder
	fmt.Fprintf(&rules, "table <local> const { %s }\n", strings.Join(local, " "))
	// A large packet of a game or a call comes in pieces. They are joined before the rules look at them: a piece alone does not
	// show that it is an answer, and would stay outside.
	fmt.Fprintf(&rules, "scrub in on %s all fragment reassemble\n", r.tunnel)
	if u, err := user.Lookup(provider); err == nil {
		id, err := strconv.ParseUint(u.Uid, 10, 32)
		if err != nil {
			return "", err
		}
		out := r.card.name
		if r.card.router.IsValid() {
			out += " " + r.card.router.String()
		}
		// What the program of ioGrid sends has chosen our card already when the firewall sees it, with our address in it. It
		// goes back to the card of the computer, and gets its address there. It keeps its port: others reach it by that.
		// What pf remembers of it counts on that card alone. Otherwise the second packet would be known in the tunnel too,
		// and stay there.
		// The answers come to our address, but at the card of the computer. macOS throws such a packet away, so that nobody
		// in the network can look for a tunnel (xnu, ip_input_check_interface). Over lo0 it is taken, and only an answer
		// that pf knows goes there.
		fmt.Fprintf(&rules, "nat on %s inet from %s to any -> (%s) static-port\n", r.card.name, r.own, r.card.name)
		// pf does not see the account of a piece of a packet, and would take each for one of ioGrid's program. What a program
		// here sends is whole when pf sees it, so pieces are those of others: virtual machines, and who shares this internet.
		fmt.Fprintf(&rules, "block drop out quick on { %s %s } proto { tcp udp } from any to ! <local> fragment\n", closed, r.tunnel)
		fmt.Fprintf(&rules, "pass out quick on %s route-to (%s) inet proto { tcp udp } from any to any user %d no state tag iogrid\n", r.tunnel, out, id)
		fmt.Fprintf(&rules, "pass out quick on %s reply-to (lo0 127.0.0.1) inet all tagged iogrid keep state (if-bound)\n", r.card.name)
		fmt.Fprintf(&rules, "pass out quick on { %s } proto { tcp udp } all user %d no state\n", closed, id)
		fmt.Fprintf(&rules, "pass in quick on { %s } proto udp from any port 53 to any user %d no state\n", closed, id)
	}
	// Whoever shares the network with this computer could send something to the address in the tunnel, as if it came from a
	// website there. macOS throws it away (xnu, ip_input_check_interface), but not while this computer is a router for
	// others: when it shares its internet, or for virtual machines on it.
	fmt.Fprintf(&rules, "block drop in quick on ! lo0 inet from any to %s\n", r.own)
	// A network can send routes along that are narrower than ours, and a program can ask for a card. So at no card does
	// anything go out to the internet, and no question for a name to anybody, except from this service.
	_, v6 := parts(1)
	for _, to := range []string{"inet proto %s from any to ! <local>", "inet6 proto %s from any to { " + strings.Join(v6, " ") + " }"} {
		fmt.Fprintf(&rules, "block return out quick on { %s } "+to+" group != %d\n", closed, "{ tcp udp }", group)
	}
	fmt.Fprintf(&rules, "block return out quick on { %s } inet proto icmp from any to ! <local>\n", closed)
	fmt.Fprintf(&rules, "block return out quick on { %s } inet6 proto ipv6-icmp from any to { %s }\n", closed, strings.Join(v6, " "))
	fmt.Fprintf(&rules, "block return out quick on { %s } proto { tcp udp } from any to any port 53 group != %d\n", closed, group)
	// So nobody is waiting for an answer there. macOS would believe one that comes to the address of the card, although it
	// has asked in the tunnel: whoever shares the network could send it to another website.
	fmt.Fprintf(&rules, "block drop in quick on { %s } proto udp from any port 53 to any group != %d\n", closed, group)
	// A piece of a packet fits no rule that names a port, and macOS puts the pieces together behind the firewall. So what
	// says that it comes from our name servers does not come in at a card at all.
	fmt.Fprintf(&rules, "block drop in quick on { %s } inet proto udp from { %s %s } to any group != %d\n", closed, nameServers[0], nameServers[1], group)
	// Out goes what has our address, and in comes only the answer to it: at the other end is somebody's computer, and no
	// router stands between that one and what listens here. A connection from before hears that its way has gone.
	// An address that nobody has on the internet is not at the other end either: whoever sits there could answer for the
	// server of a company, or for another network at home.
	fmt.Fprintf(&rules, "block drop out quick on %s inet from any to <local>\n", r.tunnel)
	fmt.Fprintf(&rules, "pass out quick on %s inet from %s to any keep state (if-bound)\n", r.tunnel, r.own)
	fmt.Fprintf(&rules, "block return out quick on %s all\nblock in quick on %s all\n", r.tunnel, r.tunnel)
	return rules.String(), nil
}

// put gives the firewall these rules in the place of those before, in one step.
func (m *mac) put(rules string) error {
	if err := isAsked(); err != nil {
		return err
	}
	var err error
	if m.token != "" && isEnabled() {
		err = run(rules, "/sbin/pfctl", "-a", anchor, "-f", "-")
	} else {
		err = m.enable(rules) // whoever switches it off for everybody makes each token worthless
	}
	if err != nil {
		return err
	}
	m.rules = rules
	m.stood, err = standing()
	return err
}

// enable gives the firewall the rules and switches it on. Its token is known only afterwards, but pf lists each with the
// number of the program that has asked. So the file says that number before the program has its rules, and with them
// begins: wherever this service ends in between, the next start finds the token.
func (m *mac) enable(rules string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "/sbin/pfctl", "-a", anchor, "-E", "-f", "-")
	var said bytes.Buffer
	c.Env, c.Stdout, c.Stderr = []string{"LC_ALL=C"}, &said, &said
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	m.isLeft = true
	if err = write(m.left, []byte(asked+strconv.Itoa(c.Process.Pid))); err != nil {
		cancel()
	} else {
		_, err = io.WriteString(in, rules)
	}
	if err = errors.Join(err, in.Close(), c.Wait()); err != nil {
		return fmt.Errorf("the firewall: %w: %s", err, bytes.TrimSpace(said.Bytes()))
	}
	_, after, _ := strings.Cut(said.String(), "Token : ")
	m.token, _, _ = strings.Cut(after, "\n")
	m.token = strings.TrimSpace(m.token)
	return write(m.left, []byte(m.token))
}

const asked = "pfctl "

// tokenOf finds the token that the pfctl with this number has got.
func tokenOf(pid string) string {
	said, _ := output("", "/sbin/pfctl", "-s", "References")
	for line := range strings.Lines(said) {
		if f := strings.Fields(line); len(f) > 2 && f[0] == pid && f[1] == "pfctl" {
			return f[2]
		}
	}
	return ""
}

// standing is what the firewall itself says that it has of us. Another program can take it away at any time.
func standing() (string, error) {
	if !isEnabled() {
		return "", errors.Join(NoWayBeside, errors.New("the firewall is off"))
	}
	if err := isAsked(); err != nil {
		return "", err
	}
	var all string
	for _, kind := range []string{"nat", "rules"} {
		said, err := output("", "/sbin/pfctl", "-a", anchor, "-s", kind)
		if err != nil {
			return "", err
		}
		all += said
	}
	return all, nil
}

func isEnabled() bool {
	said, err := output("", "/sbin/pfctl", "-s", "info")
	return err == nil && strings.Contains(said, "Status: Enabled")
}

// isAsked: the rules that macOS starts with ask ours. Another firewall may have put its own in their place.
func isAsked() error {
	for _, kind := range []string{"nat", "rules"} {
		if said, err := output("", "/sbin/pfctl", "-s", kind); err != nil || !strings.Contains(said, `anchor "com.apple/*"`) {
			return errors.Join(NoWayBeside, errors.New("the firewall does not ask our rules"), err)
		}
	}
	return nil
}

func (m *mac) release() error {
	if m.led != "" {
		// They would go with the card too, but a moment later than the rest.
		unlead(m.led)
		m.led = ""
	}
	if m.names != nil {
		m.names.end()
		m.names = nil
	}
	if !m.isLeft {
		return nil
	}
	// The rules go with or without the file. Whoever deletes the folder while they are there would stay without internet.
	token, err := os.ReadFile(m.left)
	if errors.Is(err, os.ErrNotExist) {
		token, err = []byte(m.token), nil
	}
	// No rules in the place of ours: that works also when somebody else has taken them away already.
	if err := errors.Join(err, run("", "/sbin/pfctl", "-a", anchor, "-f", "-")); err != nil {
		return err
	}
	_ = run("", "/sbin/pfctl", "-a", anchor, "-F", "all")
	mine := string(token)
	if pid, ok := strings.CutPrefix(mine, asked); ok {
		mine = tokenOf(pid)
	}
	if _, err := strconv.ParseUint(mine, 10, 64); err == nil {
		// After a restart of the computer nobody knows it any more.
		_ = run("", "/sbin/pfctl", "-X", mine)
	}
	m.token, m.rules = "", ""
	if err := os.Remove(m.left); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	m.isLeft = false
	return nil
}

// shut: a program that hears nothing tries again. One that hears that there is no way tells the person.
func (m *mac) shut() (string, error) {
	rules := strings.ReplaceAll(m.rules, "block return", "block drop")
	if err := m.put(rules); err != nil {
		return "", err
	}
	unlead(m.led)
	m.led = ""
	if m.names != nil {
		m.names.end()
		m.names = nil
	}
	return rules, nil
}

func (m *mac) stay(rules string) error {
	token, err := os.ReadFile(m.left)
	if err == nil {
		_, err = strconv.ParseUint(string(token), 10, 64)
	}
	if err == nil {
		m.token = string(token)
		err = m.put(rules)
	}
	if err != nil {
		return errors.Join(err, m.release())
	}
	return nil
}

func (m *mac) changes(ctx context.Context) <-chan struct{} {
	said := make(chan struct{}, 1)
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err == nil {
		err = unix.SetNonblock(fd, true)
	}
	if err != nil {
		return said // the engine looks every few seconds too
	}
	f := os.NewFile(uintptr(fd), "route")
	context.AfterFunc(ctx, func() { _ = f.Close() })
	go func() {
		b := make([]byte, 4096)
		for {
			if _, err := f.Read(b); err != nil && !errors.Is(err, unix.ENOBUFS) {
				return
			}
			// They come in heaps, and the network needs a moment.
			time.Sleep(time.Second)
			select {
			case said <- struct{}{}:
			default:
			}
		}
	}()
	return said
}

// peer: the system says who is at the other end.
func peer(c net.Conn) (who *unix.Xucred, err error) {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return nil, err
	}
	out := raw.Control(func(fd uintptr) { who, err = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED) })
	return who, errors.Join(out, err)
}

func (m *mac) account(c net.Conn) string {
	who, err := peer(c)
	if err != nil {
		return ""
	}
	return strconv.Itoa(int(who.Uid))
}

// mayAsk: the system says who is at the other end, and whom the screen belongs to.
func (m *mac) mayAsk(c net.Conn) bool {
	who, err := peer(c)
	if err != nil {
		return false
	}
	return who.Uid == 0 || strconv.Itoa(int(who.Uid)) == m.sits()
}

// sits: the screen belongs to the system while nobody is signed in, or somebody is just doing it.
func (m *mac) sits() string {
	var screen unix.Stat_t
	if unix.Stat("/dev/console", &screen) != nil || screen.Uid == 0 {
		return ""
	}
	return strconv.Itoa(int(screen.Uid))
}

// opens: macOS lets only those connect who may write to the file.
func (m *mac) opens(socket string) error {
	to, _ := strconv.Atoi(m.sits()) // nobody there: root
	var now unix.Stat_t
	if err := unix.Lstat(socket, &now); err != nil || int(now.Uid) == to {
		return err
	}
	return os.Lchown(socket, to, -1)
}

func (m *mac) boot() string {
	id, _ := unix.Sysctl("kern.bootsessionuuid")
	return id
}

func (m *mac) zone() (name, list string) {
	link, _ := os.Readlink("/etc/localtime")
	_, name, _ = strings.Cut(link, "zoneinfo/")
	return name, "/usr/share/zoneinfo/zone.tab"
}

// nameServers are those that the network has given for this card. macOS keeps them while ours come first.
func (m *mac) nameServers(c card) []netip.Addr {
	said, _ := output("", "/usr/sbin/scutil", "--dns")
	return serversOf(said, c.index)
}

func serversOf(said string, index int) (all []netip.Addr) {
	var here []netip.Addr
	for line := range strings.Lines(said) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " : ")
		switch name = strings.TrimSpace(name); {
		case strings.HasPrefix(name, "resolver #"):
			here = nil
		case strings.HasPrefix(name, "nameserver["):
			if a, err := netip.ParseAddr(value); err == nil {
				here = append(here, a)
			}
		case name == "if_index" && strings.HasPrefix(value, strconv.Itoa(index)+" "):
			for _, a := range here {
				if !slices.Contains(all, a) {
					all = append(all, a)
				}
			}
		}
	}
	return all
}

// held is a program that keeps something up as long as it runs.
type held struct {
	in    io.Closer
	cmd   *exec.Cmd
	ended chan struct{}
}

// ioGrid's program looks for this entry, and takes no builds while it is there (daemon/crates/workload-ios/src/mac.rs).
const names = "State:/Network/Service/io.iogrid.vpn/DNS"

// areNamesThere: the entry goes with the program that holds it, and any other program of the system can take it away.
func areNamesThere() bool {
	said, _ := output("show "+names+"\n", "/usr/sbin/scutil")
	return strings.Contains(said, nameServers[0].String())
}

// holdNames sends all questions for names to the name servers in the tunnel. An entry for every name ("") comes before the
// name servers of the network, and those stay as they are.
func holdNames() (*held, error) {
	servers := make([]string, len(nameServers))
	for i, s := range nameServers {
		servers[i] = s.String()
	}
	c := exec.Command("/usr/sbin/scutil")
	in, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	h := &held{in: in, cmd: c, ended: make(chan struct{})}
	go func() {
		_ = c.Wait()
		close(h.ended)
	}()
	if _, err := fmt.Fprintf(in, "open\nd.init\nd.add ServerAddresses * %s\nd.add SupplementalMatchDomains * \"\"\nadd %s temporary\n",
		strings.Join(servers, " "), names); err != nil {
		h.end()
		return nil, err
	}
	// Until it stands, questions would still go past the tunnel.
	for range 40 {
		if areNamesThere() {
			return h, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	h.end()
	return nil, errors.New("the name servers are not taken")
}

func (h *held) end() {
	_ = h.in.Close()
	select {
	case <-h.ended:
	case <-time.After(time.Second):
		_ = h.cmd.Process.Kill()
		<-h.ended
	}
}

func run(in, program string, args ...string) error {
	_, err := output(in, program, args...)
	return err
}

// output runs a program of the system, by its full path and with nothing of the person's settings.
func output(in, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...)
	c.Env, c.Stdin = []string{"LC_ALL=C"}, strings.NewReader(in)
	said, err := c.CombinedOutput()
	if err != nil {
		err = fmt.Errorf("%s %s: %w: %s", filepath.Base(program), args[0], err, bytes.TrimSpace(said))
	}
	return string(said), err
}
