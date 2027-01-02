package app

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/vishvananda/netlink"
)

const (
	ownName  = "org.iogrid.vpn" // who has it on the bus of this person is the one that runs
	ownPath  = dbus.ObjectPath("/org/iogrid/vpn")
	programs = "org.freedesktop.Application"
)

// Run shows the sign and the panel until the person quits or signs out. With onlySign the panel stays closed at first.
func Run(onlySign bool) error {
	if os.Getuid() == 0 {
		return errors.New("start it as yourself, not as root")
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("there is no screen here. In a terminal: iogrid-vpn on, and iogrid-vpn off")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	this := This()
	this.Earn = earning()
	a := newAgent(this, filepath.Join(homeOr("XDG_STATE_HOME", ".local/state"), "iogrid-vpn", "places"))
	a.stop, a.show = stop, browseAlone

	bus, err := session()
	if err != nil {
		// No bus and no sign: the panel alone, until nobody looks.
		if onlySign {
			return nil
		}
		a.door.closed = stop
		if err := a.open(""); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}
	defer func() { _ = bus.Close() }()
	isFirst, err := a.begin(bus, onlySign)
	if err != nil || !isFirst {
		return err
	}
	if !onlySign {
		go func() { _ = a.open("") }()
	}
	go a.watchCards(ctx.Done())
	go a.run(ctx)
	go a.watchOthers(ctx)
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-bus.Context().Done(): // the person has signed out
			return nil
		case <-minute.C:
			switch isNew, isGone := replaced(self); {
			case isGone:
				return nil
			case isNew && !a.door.isOpen() && !this.Earn.IsBusy():
				_ = bus.Close()
				return syscall.Exec(self, []string{self, "--sign"}, os.Environ()) //nolint:gosec // this program itself, after an update
			}
		}
	}
}

func session() (*dbus.Conn, error) {
	bus, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		return nil, err
	}
	if err := errors.Join(bus.Auth(nil), bus.Hello()); err != nil {
		_ = bus.Close()
		return nil, err
	}
	return bus, nil
}

// begin takes the name of the program. Where another one has it already, that one shows the panel, and false comes back.
func (a *agent) begin(bus *dbus.Conn, onlySign bool) (isFirst bool, err error) {
	t, err := newTray(bus)
	if err != nil {
		return false, err
	}
	t.opened, t.looks, t.changed = func() { _ = a.open("") }, a.opens, a.look
	a.tray = t
	a.tell = func(title, words string) {
		const notes = "org.freedesktop.Notifications"
		_ = bus.Object(notes, "/org/freedesktop/Notifications").Call(notes+".Notify", 0,
			"ioGrid VPN", uint32(0), "iogrid-vpn", title, words, []string{}, map[string]dbus.Variant{}, int32(-1)).Err
	}
	if err := bus.Export(program{a}, ownPath, programs); err != nil {
		return false, err
	}
	reply, err := bus.RequestName(ownName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return false, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		if onlySign {
			return false, nil
		}
		return false, bus.Object(ownName, ownPath).Call(programs+".Activate", 0, map[string]dbus.Variant{}).Err
	}
	a.draw()
	return true, t.follow()
}

// program is what a second start says to the first.
type program struct{ a *agent }

func (p program) Activate(map[string]dbus.Variant) *dbus.Error {
	go func() { _ = p.a.open("") }()
	return nil
}

// replaced says whether another program lies now where this one came from, or none any more.
func replaced(self string) (isNew, isGone bool) {
	now, err := os.Stat(self)
	if errors.Is(err, os.ErrNotExist) {
		time.Sleep(20 * time.Second) // in the middle of an update
		now, err = os.Stat(self)
	}
	if err != nil {
		return false, errors.Is(err, os.ErrNotExist)
	}
	mine, err := os.Stat("/proc/self/exe")
	return err == nil && !os.SameFile(now, mine), false
}

// watchCards notices when somebody switches the VPN in another way, as with the command.
func (a *agent) watchCards(done <-chan struct{}) {
	cards := make(chan netlink.LinkUpdate, 16)
	if err := netlink.LinkSubscribe(cards, done); err != nil {
		log.Print("the network cards: ", err)
		return
	}
	for c := range cards {
		if strings.HasPrefix(c.Attrs().Name, "iogrid-vpn") {
			a.look()
		}
	}
}
