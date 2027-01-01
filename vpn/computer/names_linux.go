package computer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// names makes the computer ask our name servers. Where systemd-resolved runs it hears that they belong to the card of the
// tunnel, and that they are for every name. Where the file /etc/resolv.conf does not lead to it alone, the file is ours
// while the VPN is on. What was there, a file or a link, lies beside it, moved there whole.
type names struct {
	conf, aside string
	card        int // the one that systemd-resolved has heard of
}

const nameHeader = "# Written by the VPN of ioGrid while it is on. What was here comes back: it is in resolv.conf.before-iogrid-vpn."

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
	// What lies aside is older than what somebody has put there meanwhile.
	if err := removed(n.aside); err != nil {
		return err
	}
	text := nameHeader + "\n"
	for _, s := range nameServers {
		text += "nameserver " + s.String() + "\n"
	}
	if err := os.WriteFile(n.aside, []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(n.aside, 0o644); err != nil { // whatever the umask says: everybody has to read it
		return err
	}
	err := unix.Renameat2(unix.AT_FDCWD, n.conf, unix.AT_FDCWD, n.aside, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.ENOENT) { // there was none
		return os.Rename(n.aside, n.conf)
	}
	if err != nil {
		return errors.Join(&os.PathError{Op: "exchange", Path: n.conf, Err: err}, removed(n.aside))
	}
	return nil
}

// back puts the file there again that was there, and works without knowing what happened: ours has our first line.
func (n *names) back() error {
	_, err := os.Lstat(n.aside)
	isAside := err == nil
	switch {
	case !isOurFile(n.conf): // never there, or somebody has written a newer one
		return removed(n.aside)
	case isAside && !isOurFile(n.aside):
		return os.Rename(n.aside, n.conf)
	default:
		return errors.Join(removed(n.conf), removed(n.aside))
	}
}

func isOurFile(path string) bool {
	if i, err := os.Lstat(path); err != nil || !i.Mode().IsRegular() {
		return false
	}
	text, err := os.ReadFile(path)
	return err == nil && bytes.HasPrefix(text, []byte(nameHeader))
}

// asksResolved: the file names systemd-resolved and nobody else.
func asksResolved(path string) bool {
	text, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	is := false
	for line := range strings.Lines(string(text)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "nameserver" {
			if f[1] != "127.0.0.53" && f[1] != "127.0.0.54" {
				return false
			}
			is = true
		}
	}
	return is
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
