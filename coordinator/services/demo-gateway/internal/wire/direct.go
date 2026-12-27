package wire

import (
	"net/netip"
	"regexp"
	"strings"
)

// The messages with which the visitor's page and the device find a direct way to each other
// (docs/contracts/demo-v1, "The direct way"). No SDP goes through here: only the four things in it
// that are not the same every time, each with a form of its own. So neither end can give the other
// one a description of a connection that nobody has read.

// Tries is how often a page may try in one connection, and Candidates how many addresses each side
// may name in one try. The machine sends a few small packets to each, wherever it is: with these
// limits that is a drop of water, and nobody can use it against somebody else.
const (
	Tries      = 10
	Candidates = 8
	maxTry     = 1000
	leastPort  = 1024 // below are services, never the outer port of a visitor
	maxSent    = 1 << 30
)

var (
	isUfrag = regexp.MustCompile(`^[A-Za-z0-9+/]{4,64}$`).MatchString
	isPwd   = regexp.MustCompile(`^[A-Za-z0-9+/]{22,128}$`).MatchString
	// SHA-256 of the certificate.
	isPrint = regexp.MustCompile(`^(?:[0-9A-Fa-f]{2}:){31}[0-9A-Fa-f]{2}$`).MatchString
)

type (
	endOut struct {
		T           Kind   `json:"t"`
		Try         int    `json:"try"`
		GoesOn      int    `json:"goes_on,omitempty"`
		Ufrag       string `json:"ufrag"`
		Pwd         string `json:"pwd"`
		Fingerprint string `json:"fingerprint"`
	}
	candidateOut struct {
		T    Kind   `json:"t"`
		Try  int    `json:"try"`
		IP   string `json:"ip"`
		Port int    `json:"port"`
	}
	wayOut struct {
		T   Kind   `json:"t"`
		Try int    `json:"try"`
		Way string `json:"way"`
	}
)

func (f fields) direct(kind Kind) (*Short, error) {
	m := &Short{Kind: kind}
	if !f.get("try", &m.Try) || m.Try < 1 || m.Try > maxTry {
		return nil, ErrBroken
	}
	if (kind == Direct || kind == Offer) && f["goes_on"] != nil && (!f.get("goes_on", &m.GoesOn) || m.GoesOn < 1 || m.GoesOn >= m.Try) {
		return nil, ErrBroken
	}
	switch kind {
	case Direct:
		m.Out = encode(struct {
			T      Kind `json:"t"`
			Try    int  `json:"try"`
			GoesOn int  `json:"goes_on,omitempty"`
		}{Direct, m.Try, m.GoesOn})
	case Offer, Answer:
		e := endOut{T: kind, Try: m.Try, GoesOn: m.GoesOn}
		if !f.get("ufrag", &e.Ufrag) || !f.get("pwd", &e.Pwd) || !f.get("fingerprint", &e.Fingerprint) {
			return nil, ErrBroken
		}
		if !isUfrag(e.Ufrag) || !isPwd(e.Pwd) || !isPrint(e.Fingerprint) {
			return nil, nil
		}
		e.Fingerprint = strings.ToUpper(e.Fingerprint)
		m.Out = encode(e)
	case Candidate:
		c := candidateOut{T: Candidate, Try: m.Try}
		if !f.get("ip", &c.IP) || !f.get("port", &c.Port) {
			return nil, ErrBroken
		}
		ip, err := netip.ParseAddr(c.IP)
		if ip = ip.Unmap(); err != nil || !Outside(ip) || c.Port < leastPort || c.Port > 65535 {
			return nil, nil
		}
		c.IP = ip.String()
		m.Out = encode(c)
	case Way:
		w := wayOut{T: Way, Try: m.Try}
		if !f.get("way", &w.Way) {
			return nil, ErrBroken
		}
		if w.Way != "direct" && w.Way != "relay" {
			return nil, nil
		}
		m.Direct = w.Way == "direct"
		m.Out = encode(w)
	case Sent:
		if !f.get("pictures", &m.Pictures) || !f.get("bytes", &m.Bytes) {
			return nil, ErrBroken
		}
		m.Pictures, m.Bytes = min(max(m.Pictures, 0), maxSent), min(max(m.Bytes, 0), maxSent)
	}
	return m, nil
}

// InnerToo lets addresses inside of a house count, for a test that has both ends on one machine. Only
// a test sets it, or a program that is built with the tag demo_inner (inner.go).
var InnerToo bool

var (
	unicast6 = netip.MustParsePrefix("2000::/3")
	// Outside by their form, and not where a visitor or a machine is: shared by the customers of a
	// provider, of protocols, for measuring, reserved, and IPv6 with an address of IPv4 inside.
	notOutside = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"),
	}
)

// Outside says whether ip is one of the open internet. All others are dropped: a visitor could else
// make the machine knock at what stands in the home of its owner, and a device could make the browser
// of a visitor do that in his.
func Outside(ip netip.Addr) bool {
	if InnerToo {
		return ip.IsValid() && ip.Zone() == ""
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && !unicast6.Contains(ip) {
		return false
	}
	for _, p := range notOutside {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Try tells the device that the page wants a direct way, and which STUN servers there are. goesOn: with the connection of that try, over
// another way, or 0.
func Try(try, goesOn int, stun []string) []byte {
	return encode(struct {
		T      Kind     `json:"t"`
		Try    int      `json:"try"`
		GoesOn int      `json:"goes_on,omitempty"`
		Stun   []string `json:"stun"`
	}{Direct, try, goesOn, stun})
}

// MayTry tells the page whether it may try a direct way, and with which STUN servers.
func MayTry(may bool, stun []string) []byte {
	if !may {
		return []byte(`{"t":"ways","direct":false}`)
	}
	return encode(struct {
		T      Kind     `json:"t"`
		Direct bool     `json:"direct"`
		Stun   []string `json:"stun"`
	}{Ways, true, stun})
}

// ByRelay ends a try for the device: what comes now goes through the relay.
func ByRelay(try int) []byte { return encode(wayOut{Way, try, "relay"}) }
