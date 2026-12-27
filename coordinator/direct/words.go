// Package direct is a connection that goes straight to a customer's program on a computer at somebody's home
// (docs/adr/0016, docs/contracts/direct-v1.md). This package is the end of the one who asks: the tool on a
// customer's computer, or program-gateway for requests that came in over HTTPS. The end at home is
// daemon/crates/direct. Package meet is the service that introduces the two to each other.
//
// Between the two ends is one QUIC connection. It begins over our service, which passes its packets on and
// cannot read them, and moves to a direct way as soon as one is open. When that dies it moves back. A
// connection of QUIC survives both without losing or doubling a byte (RFC 9000, section 9).
package direct

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// Protocol is the subprotocol of the WebSocket between the tool and our service, and the ALPN of the QUIC
	// connection between the two ends.
	Protocol = "iogrid-direct-1"

	// HelloWithin is what the tool has for its first message.
	HelloWithin = 5 * time.Second
	// MaxText is the most bytes of a text message, MaxDatagram of a packet that our service passes on, and
	// MaxBinary of a binary message, which has as many of them as were waiting.
	MaxText     = 8 << 10
	MaxDatagram = 1500
	MaxBinary   = 64 << 10

	// MostAddresses is how many addresses of the other end are tried in one round.
	MostAddresses = 16
	// LooksAtOnce is how many rounds one end may begin with another at once, and LookEvery the time for one more.
	// Each sends packets to addresses that the other end has named.
	LooksAtOnce = 8
	LookEvery   = 5 * time.Second
)

// The kinds of a text message.
const (
	Hello   = "hello"   // the tool, first: its version and certificate
	Welcome = "welcome" // we: which STUN servers to ask
	Home    = "home"    // we: a home that has a copy of the program, and its certificate
	Gone    = "gone"    // we: that home cannot be reached over us now
	Open    = "open"    // we, to the home: somebody wants to connect, with this certificate
	Ready   = "ready"   // the home: its certificate for this connection
	Try     = "try"     // both ends: look for a direct way, with these ICE credentials
	At      = "at"      // both ends: an address of mine
	Again   = "again"   // the home: my addresses are others now
	Way     = "way"     // the tool: which way is used now
	Count   = "count"   // both ends: what one call has used, signed
	Budget  = "budget"  // we, to the home: what may be open at a time
	Finish  = "end"     // we, to the home: this customer may not come here any more
	Bye     = "bye"     // we: the last message
)

// ByeRefused is why of the last message when the customer may not come here, or not any more.
const ByeRefused = "refused"

// The ways.
const (
	ByRelay  = "relay"
	ByDirect = "direct"
)

// Message is one text message. Slot says which home it is about, between the tool and us; the line to a home
// is about one connection only.
type Message struct {
	Kind    string `json:"t"`
	Slot    byte   `json:"slot,omitempty"`
	Version string `json:"version,omitempty"`
	Cert    []byte `json:"cert,omitempty"` // X.509, DER
	Model   string `json:"model,omitempty"`
	// Who tells the home one customer from another and says nothing else about them.
	Who  string   `json:"who,omitempty"`
	Stun []string `json:"stun,omitempty"` // host:port

	// Of a try: its number, and the credentials of ICE (RFC 8445, 5.3).
	Round    uint32 `json:"round,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	// Candidate is an address in the form of RFC 8839, 5.1.
	Candidate string `json:"candidate,omitempty"`

	// Of a way: the way, and by which kind of address of the home: host, srflx or prflx.
	Way  string `json:"way,omitempty"`
	Type string `json:"type,omitempty"`

	// Counted says that what is used here is charged by its amount.
	Counted bool `json:"counted,omitempty"`
	// Hidden says that this home tells nobody its address: there is nothing to look for, and nothing to tell it.
	Hidden bool `json:"hidden,omitempty"`
	// Of a count: the number of the call on this connection, what it has used, and the sender's signature. Of a
	// budget: Units, the most that may be open on this connection.
	Call      uint64 `json:"call,omitempty"`
	Units     uint64 `json:"units,omitempty"`
	Signature []byte `json:"signature,omitempty"`

	Why string `json:"why,omitempty"`
}

// maxStun is how many STUN servers an end asks: two, for one can be out of order.
const maxStun = 4

// The longest of what an end says about itself. ICE lets its names be longer, and nobody needs that: a check has
// to fit into one packet.
const (
	maxUser      = 64
	maxPassword  = 128
	maxCandidate = 256
	maxSignature = 80 // of ECDSA with P-256 it has at most 72
	maxCert      = 4 << 10
)

// Read takes a text message apart. Fields that it does not know are left out, a kind that it does not know is
// an error: neither end sends one that the other has not named.
func Read(raw []byte) (Message, error) {
	var m Message
	if len(raw) > MaxText {
		return m, fmt.Errorf("direct: a message of %d bytes", len(raw))
	}
	if json.Unmarshal(raw, &m) != nil {
		// Without the error of the parser: it may quote a password.
		return Message{}, errWords
	}
	ok := false
	switch m.Kind {
	case Hello:
		ok = m.Version != "" && len(m.Cert) > 0
	case Welcome:
		ok = len(m.Stun) <= maxStun
	case Home:
		ok = m.Slot > 0 && len(m.Cert) > 0
	case Gone:
		ok = m.Slot > 0
	case Open:
		ok = len(m.Cert) > 0 && len(m.Stun) <= maxStun
	case Ready:
		ok = len(m.Cert) > 0
	case Try:
		// RFC 8445, 5.3: at least 24 and 128 bits.
		ok = m.Round > 0 && isICE(m.User, 4, maxUser) && isICE(m.Password, 22, maxPassword)
	case At:
		ok = m.Round > 0 && m.Candidate != "" && len(m.Candidate) <= maxCandidate
	case Again, Budget, Finish:
		ok = true
	case Way:
		ok = m.Way == ByRelay || m.Way == ByDirect
	case Count:
		ok = m.Call > 0 && m.Units > 0 && len(m.Signature) > 0 && len(m.Signature) <= maxSignature
	case Bye:
		ok = m.Why != ""
	}
	if !ok || len(m.Cert) > maxCert {
		return Message{}, errWords
	}
	return m, nil
}

// isICE says whether this is a name or a password of ICE: letters, digits, + and / (RFC 8839, 5.4).
func isICE(text string, least, most int) bool {
	for _, r := range text {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '+', r == '/':
		default:
			return false
		}
	}
	return len(text) >= least && len(text) <= most
}

var errWords = errors.New("direct: a message that is not in the contract")

// Write is the message as it is sent.
func (m Message) Write() []byte {
	raw, err := json.Marshal(m)
	if err != nil {
		panic("direct: " + err.Error()) // a message has only words and numbers
	}
	return raw
}
