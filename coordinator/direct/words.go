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
	Budget  = "budget"  // we, to the home: what may be used in all
	Bye     = "bye"     // we: the last message
)

// The ways.
const (
	ByRelay  = "relay"
	ByDirect = "direct"
)

// Message is one text message. Slot says which home it is about, between the tool and us; the line to a home
// is about one connection only.
type Message struct {
	Kind    string   `json:"t"`
	Slot    byte     `json:"slot,omitempty"`
	Version string   `json:"version,omitempty"`
	Cert    []byte   `json:"cert,omitempty"` // X.509, DER
	Model   string   `json:"model,omitempty"`
	Stun    []string `json:"stun,omitempty"` // host:port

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
	// Of a count: the number of the call on this connection, what it has used, whether the sender did not see
	// its end, and the sender's signature. Of a budget: Units, all that may be used on this connection.
	Call      uint64 `json:"call,omitempty"`
	Units     uint64 `json:"units,omitempty"`
	Broken    bool   `json:"broken,omitempty"`
	Signature []byte `json:"signature,omitempty"`

	Why string `json:"why,omitempty"`
}

// maxStun is how many STUN servers an end asks: two, for one can be out of order.
const maxStun = 4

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
		ok = m.Round > 0 && len(m.User) >= 4 && len(m.Password) >= 22
	case At:
		ok = m.Round > 0 && m.Candidate != ""
	case Again:
		ok = true
	case Way:
		ok = m.Way == ByRelay || m.Way == ByDirect
	case Count:
		ok = m.Call > 0 && len(m.Signature) > 0
	case Budget:
		ok = true
	case Bye:
		ok = m.Why != ""
	}
	if !ok {
		return Message{}, errWords
	}
	return m, nil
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
