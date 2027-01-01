package computer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// names makes the computer ask our name servers. Where systemd-resolved runs it hears that they belong to the card of the
// tunnel, and that they are for every name. Where the file /etc/resolv.conf does not lead to it alone, the file is ours
// while the VPN is on. What was there, a file or a link, lies beside it, moved there whole.
type names struct {
	conf, aside string
	first       string      // what the person had, when what lies aside is of another VPN
	beside      func() bool // another VPN has a tunnel now
	card        int         // the one that systemd-resolved has heard of
}

func namesAt(conf string, beside func() bool) names {
	return names{conf: conf, aside: conf + ".before-iogrid-vpn", first: conf + ".before-every-vpn", beside: beside}
}

const (
	nameHeader = "# Written by the VPN of ioGrid while it is on. What was here comes back: it is in resolv.conf.before-iogrid-vpn."
	lostHeader = "# Written by the VPN of ioGrid, which is off now. Nobody knows any more what was here before."
)

const (
	resolved     = "org.freedesktop.resolve1"
	resolvedRoot = "/org/freedesktop/resolve1"
)

type nameServer struct {
	Family  int32
	Address []byte
}

type nameDomain struct {
	Name      string
	RouteOnly bool
}

func wantedNames() (servers []nameServer, all []nameDomain) {
	for _, s := range nameServers {
		servers = append(servers, nameServer{unix.AF_INET, s.AsSlice()})
	}
	return servers, []nameDomain{{".", true}}
}

func (n *names) take(card int) error {
	runs, err := n.tell(card)
	if err != nil {
		return err
	}
	if runs && asksResolved(n.conf) {
		return nil
	}
	return n.write()
}

// tell makes systemd-resolved ask at this card, if it runs.
func (n *names) tell(card int) (runs bool, err error) {
	servers, all := wantedNames()
	return onBus(resolved, func(ctx context.Context, bus *dbus.Conn) error {
		n.card = card
		manager := bus.Object(resolved, resolvedRoot)
		call := func(what string, args ...any) error {
			return manager.CallWithContext(ctx, resolved+".Manager."+what, dbus.FlagNoAutoStart, args...).Err
		}
		// It hears of a new card a moment later than we do.
		for {
			err := call("SetLinkDNS", int32(card), servers)
			var no dbus.Error
			if errors.As(err, &no) && no.Name == resolved+".NoSuchLink" && ctx.Err() == nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			if err != nil {
				return err
			}
			break
		}
		if err := errors.Join(call("SetLinkDomains", int32(card), all), call("SetLinkDefaultRoute", int32(card), true)); err != nil {
			return err
		}
		return call("FlushCaches") // what it knows came from the network
	})
}

func (n *names) hold(card int) bool {
	var servers []nameServer
	var all []nameDomain
	runs, err := onBus(resolved, func(ctx context.Context, bus *dbus.Conn) error {
		var path dbus.ObjectPath
		if err := bus.Object(resolved, resolvedRoot).CallWithContext(ctx, resolved+".Manager.GetLink", dbus.FlagNoAutoStart, int32(card)).Store(&path); err != nil {
			return err
		}
		link := bus.Object(resolved, path)
		return errors.Join(link.StoreProperty(resolved+".Link.DNS", &servers), link.StoreProperty(resolved+".Link.Domains", &all))
	})
	if err != nil {
		return false
	}
	if runs {
		wantServers, wantAll := wantedNames()
		if !reflect.DeepEqual(servers, wantServers) || !reflect.DeepEqual(all, wantAll) {
			return false
		}
	}
	return runs && asksResolved(n.conf) || isOurFile(n.conf)
}

func (n *names) release() error {
	err := n.back()
	if n.card == 0 {
		return err
	}
	_, told := onBus(resolved, func(ctx context.Context, bus *dbus.Conn) error {
		e := bus.Object(resolved, resolvedRoot).CallWithContext(ctx, resolved+".Manager.RevertLink", dbus.FlagNoAutoStart, int32(n.card)).Err
		var no dbus.Error
		if errors.As(e, &no) && no.Name == resolved+".NoSuchLink" {
			return nil
		}
		return e
	})
	if told == nil {
		n.card = 0
	}
	return errors.Join(err, told)
}

// write puts our file into the place of the one that is there, in one step: nobody finds none.
func (n *names) write() error {
	if isOurFile(n.conf) {
		return nil
	}
	for _, step := range []func() error{n.mend, n.makeRoom, func() error { return writeOurs(n.aside, nameHeader) }} {
		if err := step(); err != nil {
			return err
		}
	}
	err := unix.Renameat2(unix.AT_FDCWD, n.conf, unix.AT_FDCWD, n.aside, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.ENOENT) { // there was none, and that ours lies aside as well says so
		return writeOurs(n.conf, nameHeader)
	}
	if err != nil {
		return errors.Join(&os.PathError{Op: "exchange", Path: n.conf, Err: err}, removed(n.aside))
	}
	return nil
}

// makeRoom is for the file that is about to be replaced. What lies aside is older, and goes. Not when the newer one is of
// another VPN: that one goes with its tunnel, and then the person needs again what they had before.
func (n *names) makeRoom() error {
	if !n.beside() {
		return errors.Join(removed(n.aside), removed(n.first))
	}
	if isTheirs(n.aside) && !isTheirs(n.first) {
		return os.Rename(n.aside, n.first)
	}
	return removed(n.aside)
}

// before is what belongs into our place when the VPN is off, or "".
func (n *names) before() string {
	isFirst := isTheirs(n.first)
	switch {
	case isTheirs(n.aside) && (!isFirst || n.beside() || sameWriter(n.aside, n.first)):
		return n.aside
	case isFirst:
		return n.first
	}
	return ""
}

// sameWriter: both files begin with the same remark, so the program of the network has written both, the newer one in
// another network. That one counts.
func sameWriter(a, b string) bool {
	first := func(path string) string {
		text, _ := os.ReadFile(path)
		line, _, _ := strings.Cut(string(text), "\n")
		return line
	}
	return strings.HasPrefix(first(a), "#") && first(a) == first(b)
}

// mend: after a power cut our place can be empty, or hold something that is no text. Then what was there comes back.
func (n *names) mend() error {
	if before := n.before(); before != "" && !isOurFile(n.conf) && len(asked(n.conf)) == 0 {
		return os.Rename(before, n.conf)
	}
	return nil
}

// back puts the file there again that was there, and works without knowing what happened: ours has our first line. It may
// be there although the VPN is off: another VPN that has found it puts it back when it ends.
func (n *names) back() error {
	if err := n.mend(); err != nil {
		return err
	}
	if isOurFile(n.conf) {
		var err error
		if before := n.before(); before != "" {
			err = os.Rename(before, n.conf)
		} else if isOurFile(n.aside) { // there was none
			err = removed(n.conf)
		} else if err = errors.Join(writeOurs(n.aside, lostHeader), os.Rename(n.aside, n.conf)); err == nil { // better than none
			err = errors.New("nobody knows any more what was in " + n.conf + ", so our name servers stay there")
		}
		if err != nil {
			return err
		}
	}
	err := removed(n.aside)
	if isTheirs(n.first) && !n.beside() {
		err = errors.Join(err, removed(n.first))
	}
	return err
}

// writeOurs makes a new file with our name servers. What is in it is on the disk before anything else happens.
func writeOurs(path, header string) error {
	text := header + "\n"
	for _, s := range nameServers {
		text += "nameserver " + s.String() + "\n"
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	// Whatever the umask says: everybody has to read it.
	return errors.Join(err, f.Chmod(0o644), f.Sync(), f.Close())
}

func isOurFile(path string) bool {
	if i, err := os.Lstat(path); err != nil || !i.Mode().IsRegular() {
		return false
	}
	text, err := os.ReadFile(path)
	return err == nil && bytes.HasPrefix(text, []byte(nameHeader))
}

// isTheirs: something is there, and it is not ours.
func isTheirs(path string) bool {
	_, err := os.Lstat(path)
	return err == nil && !isOurFile(path)
}

// anotherVPN: a tunnel is there that is neither ours nor the one of ioGrid's program. The card of a virtual machine is of
// the same kind, but looks like a wire.
func anotherVPN() bool {
	links, _ := netlink.LinkList()
	return slices.ContainsFunc(links, func(l netlink.Link) bool {
		a := l.Attrs()
		return isTunnel(l) && a.EncapType != "ether" && a.Name != exits && !strings.HasPrefix(a.Name, tunnels)
	})
}

// asked are the name servers in such a file.
func asked(path string) (servers []string) {
	text, _ := os.ReadFile(path)
	for line := range strings.Lines(string(text)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "nameserver" {
			servers = append(servers, f[1])
		}
	}
	return servers
}

// asksResolved: the file names systemd-resolved and nobody else.
func asksResolved(path string) bool {
	servers := asked(path)
	return len(servers) > 0 && !slices.ContainsFunc(servers, func(s string) bool { return s != "127.0.0.53" && s != "127.0.0.54" })
}

// onBus does something with a service of the system, if it runs. None is started for us.
func onBus(service string, do func(context.Context, *dbus.Conn) error) (runs bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	bus, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return false, nil // no bus, no service
	}
	defer func() { _ = bus.Close() }()
	if err := bus.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, service).Store(&runs); err != nil || !runs {
		return false, err
	}
	return true, do(ctx, bus)
}
