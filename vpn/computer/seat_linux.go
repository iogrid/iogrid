package computer

import (
	"context"
	"errors"
	"net"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Group is for computers without a screen: who is in it may use the VPN there. Nobody is in it by itself.
const Group = "iogrid-vpn"

const login = "org.freedesktop.login1"

// sitting is one of a person, or of the program that asks for the password, as logind knows it.
type sitting struct {
	uid              uint32
	seat             string // the screen and keyboard it belongs to, or ""
	class, kind      string
	isActive, isAway bool
}

// peer: the system says who is at the other end, and in which groups.
func peer(c net.Conn) (uid uint32, in []uint32, err error) {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, nil, err
	}
	out := raw.Control(func(fd uintptr) {
		var who *unix.Ucred
		if who, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED); err == nil {
			uid = who.Uid
			in, err = peerGroups(fd)
		}
	})
	return uid, in, errors.Join(out, err)
}

func (l *linux) account(c net.Conn) string {
	uid, _, err := peer(c)
	if err != nil {
		return ""
	}
	return strconv.Itoa(int(uid))
}

// mayAsk: the system says who is at the other end, and who sits at the screen.
func (l *linux) mayAsk(c net.Conn) bool {
	uid, in, err := peer(c)
	if err != nil {
		return false
	}
	if uid == 0 || l.isContainer && int(uid) == os.Getuid() {
		return true
	}
	all, err := l.seats.look()
	if err != nil {
		return false
	}
	g, err := user.LookupGroup(Group)
	isIn := err == nil && slices.ContainsFunc(in, func(gid uint32) bool { return strconv.Itoa(int(gid)) == g.Gid })
	return sits(all, uid) || isIn && !hasScreen(all)
}

// seats is one question to logind for all who wait for its answer: however many knock, the person at the screen waits for
// two of them at most.
type seats struct {
	mu  sync.Mutex
	now func() ([]sitting, error)
}

func (s *seats) look() ([]sitting, error) {
	s.mu.Lock()
	if s.now == nil {
		s.now = sync.OnceValues(func() ([]sitting, error) {
			defer func() {
				s.mu.Lock()
				s.now = nil
				s.mu.Unlock()
			}()
			return sessions()
		})
	}
	ask := s.now
	s.mu.Unlock()
	return ask()
}

// sits: the person at this computer now. Who comes over the network does not.
func sits(all []sitting, uid uint32) bool {
	return slices.ContainsFunc(all, func(s sitting) bool {
		return s.uid == uid && s.isActive && !s.isAway && s.seat != "" && strings.HasPrefix(s.class, "user")
	})
}

// sits is the one person at the screen. Without a screen nobody is: on a server each account speaks for itself.
func (l *linux) sits() string {
	if l.isContainer {
		return ""
	}
	all, err := l.seats.look()
	if err != nil {
		return ""
	}
	return theOne(all)
}

func theOne(all []sitting) string {
	if !hasScreen(all) {
		return ""
	}
	one := ""
	for _, s := range all {
		who := strconv.Itoa(int(s.uid))
		if !sits(all, s.uid) || who == one {
			continue
		}
		if one != "" {
			return "" // several, with a screen each
		}
		one = who
	}
	return one
}

// hasScreen: somebody sits there in front of windows, or may sign in there.
func hasScreen(all []sitting) bool {
	return slices.ContainsFunc(all, func(s sitting) bool {
		return s.seat != "" && (s.kind == "x11" || s.kind == "wayland" || s.kind == "mir")
	})
}

// sessions are none where there is no logind.
func sessions() (all []sitting, err error) {
	_, err = onBus(login, func(ctx context.Context, bus *dbus.Conn) error {
		var list []struct {
			ID   string
			UID  uint32
			Name string
			Seat string
			Path dbus.ObjectPath
		}
		if err := bus.Object(login, "/org/freedesktop/login1").CallWithContext(ctx, login+".Manager.ListSessions", dbus.FlagNoAutoStart).Store(&list); err != nil {
			return err
		}
		for _, one := range list {
			var p map[string]dbus.Variant
			if err := bus.Object(login, one.Path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", dbus.FlagNoAutoStart, login+".Session").Store(&p); err != nil {
				continue // it has just ended
			}
			s := sitting{uid: one.UID, seat: one.Seat}
			s.class, _ = p["Class"].Value().(string)
			s.kind, _ = p["Type"].Value().(string)
			s.isActive, _ = p["Active"].Value().(bool)
			s.isAway, _ = p["Remote"].Value().(bool)
			all = append(all, s)
		}
		return nil
	})
	return all, err
}

// peerGroups are all groups of whoever is at the other end.
func peerGroups(fd uintptr) ([]uint32, error) {
	for room := 64; ; {
		in := make([]uint32, room)
		size := uint32(4 * room)
		_, _, no := unix.Syscall6(unix.SYS_GETSOCKOPT, fd, unix.SOL_SOCKET, unix.SO_PEERGROUPS, uintptr(unsafe.Pointer(&in[0])), uintptr(unsafe.Pointer(&size)), 0)
		switch {
		case no == 0:
			return in[:size/4], nil
		case no == unix.ERANGE && int(size) > 4*room: // it says how many there are
			room = int(size) / 4
		default:
			return nil, no
		}
	}
}
