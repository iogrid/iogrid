package way

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"
)

// How others can come to this computer: docs/contracts/direct-v1.md, section 3.

// stunTries is how often a STUN server is asked in a round, with these pauses after each time. The last one is only for the
// answer.
const stunTries = 3

var stunPauses = [stunTries]time.Duration{300 * time.Millisecond, 800 * time.Millisecond, time.Second}

// reachOf is what the addresses tell under which several servers have seen the same socket; empty: nothing yet. all: no
// other answer will come.
func reachOf(seen []netip.AddrPort, all bool) string {
	switch {
	case slices.ContainsFunc(seen, func(a netip.AddrPort) bool { return a != seen[0] }):
		return "hard"
	case !all:
		return ""
	case len(seen) > 0:
		return "usual"
	}
	return "none"
}

// hasV6: packets for the internet can leave by IPv6, from an address that others can come to.
func hasV6(leavesFrom func(netip.AddrPort) netip.Addr) bool {
	return sixFrom(leavesFrom).IsValid()
}

// sixFrom is that address. No router puts another one there, so it is the one that is seen.
func sixFrom(leavesFrom func(netip.AddrPort) netip.Addr) netip.Addr {
	a := leavesFrom(netip.MustParseAddrPort("[2001:4860:4860::8888]:53"))
	if !a.Is6() || !isOutside(a) {
		return netip.Addr{}
	}
	return a
}

// Look finds out how others can come to this computer, without a tunnel. stun are servers with their ports. It takes two
// seconds at most when the names are found.
func Look(ctx context.Context, stun []string) (reach string, v6 bool, err error) {
	v6 = hasV6(leavesFrom)
	t := &Tunnel{ctx: ctx, cfg: Config{LookUp: func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}}}
	servers := slices.DeleteFunc(t.addressesOf(stun), func(a netip.AddrPort) bool { return !a.Addr().Is4() })
	if len(servers) == 0 {
		return "", v6, errors.New("there is no server to ask for the own address")
	}
	socket, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return "", v6, err
	}
	defer func() { _ = socket.Close() }()
	asked, seen := map[stunID]netip.AddrPort{}, map[netip.AddrPort]netip.AddrPort{}
	answers := func() (all []netip.AddrPort) {
		for _, a := range seen {
			all = append(all, a)
		}
		return all
	}
	b := make([]byte, 1500)
	for _, pause := range stunPauses {
		for _, server := range servers {
			if _, ok := seen[server]; !ok {
				id, q := stunQuestion()
				asked[id] = server
				_, _ = socket.WriteToUDPAddrPort(q, server)
			}
		}
		for until := time.Now().Add(pause); len(seen) < len(servers); {
			if err := ctx.Err(); err != nil {
				return "", v6, err
			}
			_ = socket.SetReadDeadline(until)
			n, err := socket.Read(b)
			if errors.Is(err, net.ErrClosed) || time.Now().After(until) {
				break
			}
			if id, at, ok := readSTUN(b[:max(n, 0)]); err == nil && ok && asked[id].IsValid() {
				seen[asked[id]] = at
			}
		}
		if reach = reachOf(answers(), len(seen) == len(servers)); reach != "" {
			return reach, v6, nil
		}
	}
	return reachOf(answers(), true), v6, nil
}
