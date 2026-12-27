package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// The direct way between this machine and the browser of the visitor (docs/contracts/demo-v1, "The
// direct way"). Its messages go through the relay, which checks them. What comes over the direct way
// itself nobody has checked before: that is ReadDirect.

// Channel is the one data channel. Both sides know of it, so none is ever opened by a message.
// Nothing in it is sent a second time: what is lost comes through the relay.
const (
	Channel   = "hands"
	ChannelID = 0
)

// Alive goes over the channel, and the page sends it back as it is. A side that has heard nothing for
// Silent goes back to the relay.
const (
	AliveEvery = 100 // milliseconds
	Silent     = 500
	// HandsASecond of the visitor count; what is more comes through the relay, which slows it down.
	HandsASecond = 120
	// Candidates of each side count in one try.
	Candidates = 8
)

// End is one end of the direct way: what is new in the description of each connection.
type End struct {
	Ufrag       string // of ICE
	Pwd         string
	Fingerprint string // SHA-256 of the certificate, as AB:CD:...
}

// EndOf takes the password of a description that the library here has made. print is of the certificate.
func EndOf(sdp, print string) End {
	field := func(name string) string {
		_, after, _ := strings.Cut(sdp, "a="+name+":")
		value, _, _ := strings.Cut(after, "\r\n")
		return value
	}
	return End{Ufrag: field("ice-ufrag"), Pwd: field("ice-pwd"), Fingerprint: print}
}

// Offer is our end of a try. goesOn: with the connection that this try has made, and 0 for a new one.
func Offer(try, goesOn int, e End) []byte {
	return write(struct {
		T           string `json:"t"`
		Try         int    `json:"try"`
		GoesOn      int    `json:"goes_on,omitempty"`
		Ufrag       string `json:"ufrag"`
		Pwd         string `json:"pwd"`
		Fingerprint string `json:"fingerprint"`
	}{"offer", try, goesOn, e.Ufrag, e.Pwd, strings.ToUpper(e.Fingerprint)})
}

// Candidate is where this machine may be reached.
func Candidate(try int, at netip.AddrPort) []byte {
	return write(struct {
		T    string `json:"t"`
		Try  int    `json:"try"`
		IP   string `json:"ip"`
		Port uint16 `json:"port"`
	}{"candidate", try, at.Addr().Unmap().String(), at.Port()})
}

// ByRelay says that a try is over, and that the pictures come through the relay.
func ByRelay(try int) []byte {
	return write(struct {
		T   string `json:"t"`
		Try int    `json:"try"`
		Way string `json:"way"`
	}{"way", try, "relay"})
}

// Sent tells the relay what has gone directly since the last time.
func Sent(try, pictures, bytes int) []byte {
	return write(struct {
		T        string `json:"t"`
		Try      int    `json:"try"`
		Pictures int    `json:"pictures"`
		Bytes    int    `json:"bytes"`
	}{"sent", try, pictures, bytes})
}

// Alive is the word that the page sends back.
func Alive(n uint32) []byte {
	return []byte(`{"t":"alive","n":` + strconv.FormatUint(uint64(n), 10) + `,"every":` + strconv.Itoa(AliveEvery) + `}`)
}

// CandidateLine is the candidate m as ICE writes it. All are of one kind: the address that a server
// outside has seen.
func CandidateLine(m Message) string {
	return "candidate:1 1 udp 1677729535 " + m.IP + " " + strconv.Itoa(m.Port) + " typ srflx raddr 0.0.0.0 rport 0"
}

// AnswerSDP is the description of the visitor's end. All but the End is the same each time, and
// written here, not by him.
func AnswerSDP(e End) string { return description(e, "active", "recvonly") }

// OfferSDP is the description of the device's end, as the page writes it. This side needs it only where a
// program stands in for the page.
func OfferSDP(e End) string { return description(e, "actpass", "sendonly") }

// description is both descriptions of the contract.
func description(e End, setup, direction string) string {
	end := []string{
		"c=IN IP4 0.0.0.0",
		"a=ice-ufrag:" + e.Ufrag,
		"a=ice-pwd:" + e.Pwd,
		"a=ice-options:trickle",
		"a=fingerprint:sha-256 " + strings.ToUpper(e.Fingerprint),
		"a=setup:" + setup,
	}
	lines := slices.Concat([]string{
		"v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "t=0 0", "a=group:BUNDLE 0 1",
		"m=video 9 UDP/TLS/RTP/SAVPF 102",
	}, end, []string{
		"a=mid:0",
		"a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01",
		"a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/playout-delay",
		"a=" + direction,
	}, streamOf(direction), []string{
		"a=rtcp-mux", "a=rtcp-rsize",
		"a=rtpmap:102 H264/90000",
		"a=rtcp-fb:102 transport-cc", "a=rtcp-fb:102 nack", "a=rtcp-fb:102 nack pli",
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
	}, end, []string{
		"a=mid:1", "a=sctp-port:5000", "a=max-message-size:" + strconv.Itoa(MaxMessage),
	})
	return strings.Join(lines, "\r\n") + "\r\n"
}

func streamOf(direction string) []string {
	if direction == "sendonly" {
		return []string{"a=msid:demo screen"}
	}
	return nil
}

var errBroken = errors.New("broken message")

// ReadDirect reads a message that came over the channel, as strictly as the relay reads the others, and
// gives what the relay would have given. ok is false for one that is unknown: it counts for nothing.
// An error ends the try.
func ReadDirect(raw []byte) (m Message, ok bool, err error) {
	f, err := open(raw)
	if err != nil {
		return m, false, err
	}
	if !f.get("t", &m.T) {
		return m, false, errBroken
	}
	word := func(name string, into *string, list ...string) (bool, error) {
		if !f.get(name, into) {
			return false, errBroken
		}
		return slices.Contains(list, *into), nil
	}
	_ = f.get("try", &m.Try) // only where the connection goes on after a try
	switch m.T {
	case "alive", "restart":
		ok = true
	case "touch":
		if ok, err = word("phase", &m.Phase, "down", "move", "up"); !ok || !f.get("x", &m.X) || !f.get("y", &m.Y) || !f.get("id", &m.ID) || m.ID < 0 || m.ID > 1 {
			return m, false, errBroken
		}
		m.X, m.Y = part(m.X), part(m.Y)
	case "text":
		if !f.get("text", &m.Text) {
			return m, false, errBroken
		}
		m.Text = printable(m.Text)
		ok = m.Text != ""
	case "key":
		ok, err = word("key", &m.Key, "enter", "delete", "tab", "escape", "arrow-up", "arrow-down", "arrow-left", "arrow-right", "clear")
	case "button":
		ok, err = word("name", &m.Name, "home", "back")
	case "rotate":
		ok, err = word("to", &m.To, "portrait", "landscape")
	case "link":
		if !f.get("id", &m.ID) || !f.get("link", &m.Link) || m.ID < 1 {
			return m, false, errBroken
		}
		ok = isLink(m.Link)
	default:
		return m, false, nil
	}
	if err != nil || !f.get("n", &m.N) || m.N == 0 {
		return m, false, errBroken
	}
	return m, ok, nil
}

type fields map[string]json.RawMessage

// open takes a message apart: one object, with every name once.
func open(raw []byte) (fields, error) {
	if len(raw) > MaxMessage {
		return nil, errBroken
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, errBroken
	}
	f := fields{}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok || f[name] != nil {
			return nil, errBroken
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, errBroken
		}
		f[name] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, errBroken
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errBroken
	}
	return f, nil
}

func (f fields) get(name string, into any) bool {
	raw := f[name]
	return raw != nil && string(raw) != "null" && json.Unmarshal(raw, into) == nil
}

func part(v float64) float64 { return math.Round(min(max(v, 0), 1)*1e5) / 1e5 }

// printable takes the control characters out of a text, and cuts it after 1000 characters.
func printable(s string) string {
	n := 0
	return strings.Map(func(r rune) rune {
		if n == 1000 || r != '\n' && r != '\t' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029') {
			return -1
		}
		n++
		return r
	}, s)
}

// Reachable says whether a candidate of the visitor is an address of the open internet. The relay has
// looked at that already. It is done again here, because here is the home that would be knocked at.
func Reachable(m Message) bool {
	ip, err := netip.ParseAddr(m.IP)
	return err == nil && m.Port >= 1024 && m.Port <= 65535 && Outside(ip)
}

// InnerToo lets addresses inside of a house count, for a test that has both ends on one machine. Only
// a test sets it, or a program that is built with the tag demo_inner (inner.go).
var InnerToo bool

var outsideOnly = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"),
}

var unicast6 = netip.MustParsePrefix("2000::/3")

// Outside says whether ip is one of the open internet.
func Outside(ip netip.Addr) bool {
	if ip = ip.Unmap(); InnerToo {
		return ip.IsValid() && ip.Zone() == ""
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && ip.Zone() == "" && (ip.Is4() || unicast6.Contains(ip)) &&
		!slices.ContainsFunc(outsideOnly, func(p netip.Prefix) bool { return p.Contains(ip) })
}
