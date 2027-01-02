package way

import (
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// A computer that belongs to somebody else says where it is, and that can be anybody's address. So what goes to addresses
// from which nobody has answered yet has a limit, and some are never asked. docs/contracts/vpn-way-v1.md, section 5; the
// home's end has the same for whoever comes to it (daemon/crates/home-vpn/src/budget.rs).

// bucket holds so much at once, and gets so much more each second.
type bucket struct {
	left, most, aSecond float64
	at                  time.Duration
}

func full(most, aSecond float64) bucket { return bucket{left: most, most: most, aSecond: aSecond} }

func (b *bucket) take(now time.Duration) bool {
	b.left = min(b.left+max(now-b.at, 0).Seconds()*b.aSecond, b.most)
	b.at = max(b.at, now)
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}

// budget belongs to a tunnel and not to an introduction, so a new one does not begin it anew.
type budget struct {
	// questions are those to the addresses that the other end has named: six, and each is asked seven times in a round.
	questions bucket
	// turns are those of many packets: ports are guessed, or many sockets ask.
	turns bucket
}

// turnEvery is how soon many packets go again at the earliest.
const turnEvery = 20 * time.Second

func newBudget() *budget {
	return &budget{questions: full(300, 10), turns: full(1, 1/turnEvery.Seconds())}
}

// nextTurn is when there is one, after a no.
func (b *budget) nextTurn() time.Duration {
	return b.turns.at + time.Duration((1-b.turns.left)*float64(turnEvery)) + time.Microsecond
}

// mostNamed is how many addresses a stranger may name at once.
const mostNamed = 6

// isElsewhere: somebody else may be there, which is in the internet and not in the network of this computer, whose own
// addresses are own.
func isElsewhere(a netip.Addr, own []netip.Addr) bool {
	if a.Is4() {
		first := a.As4()[0]
		return isOutside(a) && first != 0 && first < 224 && !slices.Contains(own, a)
	}
	// The largest network that a home gets.
	network := func(a netip.Addr) netip.Prefix { p, _ := a.Prefix(48); return p }
	return a.As16()[0]&0xe0 == 0x20 && !slices.ContainsFunc(own, func(o netip.Addr) bool { return o.Is6() && network(o) == network(a) })
}

// guestToken is how the credential for somebody else's home begins.
const guestToken = "iogvg_"

// isStrangers: with this credential the computer at the other end is somebody else's. A pass says it when it is one's own;
// one that cannot be read says nothing.
func isStrangers(credential string, isPass bool) bool {
	if !isPass {
		return strings.HasPrefix(credential, guestToken)
	}
	var pass struct {
		Own bool `json:"own"`
	}
	if parts := strings.Split(credential, "."); len(parts) == 3 {
		body, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(body, &pass)
	}
	return !pass.Own
}
