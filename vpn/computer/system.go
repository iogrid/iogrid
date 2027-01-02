package computer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

// system is what differs between the kinds of computers. Everything else of the VPN is the same on all of them.
type system interface {
	// card is the one that leads to the internet now, past any tunnel of ours.
	card() (card, error)
	// tie keeps a socket on that card, whatever the routes say.
	tie(card) control
	// tunnel makes a card whose packets come to this program. It has the address, and nothing goes into it yet.
	tunnel(own netip.Addr, turn int) (tun.Device, error)
	// take sends everything that leaves this computer into the tunnel: packets and names, and IPv6 so that it goes
	// nowhere else. What the account of ioGrid's program sends goes out at the card all the same. Calling it again
	// replaces what it did before, without a moment in which something gets past.
	take(routes) error
	// holds: what take has done is still so.
	holds(routes) bool
	// release puts back whatever take has changed, also in an earlier run of this program that could not do it.
	release() error
	// changes says something whenever the network of the computer may be another one.
	changes(context.Context) <-chan struct{}
	// account is who is at the other end of this connection, in the system's own words, or "" when it does not say. It
	// asks nobody but the kernel, because everybody waits for it.
	account(net.Conn) string
	// mayAsk: whoever is at the other end of this connection sits at this computer, or is its administrator.
	mayAsk(net.Conn) bool
	// boot names the present run of the system: another one after each restart of the computer.
	boot() string
	// zone is the time zone that is set here, like "Europe/Zurich", and the file with where the zones are.
	zone() (name, list string)
}

// sitter is a system that knows whom the screen belongs to now. Empty: nobody, as while somebody signs in.
type sitter interface{ sits() string }

// doorkeeper is a system that gives the file of the socket to whoever sits at the screen, and then lets nobody else but root
// connect to it. Where any account may knock, one that does nothing else keeps everybody from being heard.
type doorkeeper interface{ opens(socket string) error }

// renewed is a system whose service takes its next version by itself (update.go).
type renewed interface {
	// shut ends what take has done, but for the firewall: until the next version of this program has a tunnel, nothing
	// leaves this computer, and what is on its way waits. It returns the rules for that one, whose stay goes on with them.
	shut() (rules string, err error)
	// stay is the release of a run that follows on a shut. Where it cannot go on with the rules, it is a release.
	stay(rules string) error
}

// card is a network card, and the router behind it. Some have none: another VPN, a modem.
type card struct {
	name   string
	index  int
	router netip.Addr
}

// routes say what take has to do.
type routes struct {
	tunnel string // the name of the tunnel's card
	own    netip.Addr
	card   card
	// turn counts the tunnels: two stand side by side while the next one takes over.
	turn int
}

// In the tunnel. As on the iPhone without "Shield".
var nameServers = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("1.0.0.1")}

const mtu = 1280

var (
	errNoCard = errors.New("no card leads to the internet")
	errNotYet = errors.New("the VPN is not on this system yet")
)

// Close is the last thing that the service does. Some systems keep something between two tunnels.
func (e *Engine) Close() {
	if s, ok := e.sys.(io.Closer); ok {
		if err := s.Close(); err != nil {
			e.log.Print("at the end: ", err)
		}
	}
}

// dialer makes connections that stay on the card.
func dialer(s system) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := s.card()
		if err != nil {
			return nil, errors.Join(Offline, err)
		}
		d := net.Dialer{Timeout: 8 * time.Second, Control: s.tie(c)}
		return d.DialContext(ctx, network, address)
	}
}
