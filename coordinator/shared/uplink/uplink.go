// Package uplink names what the internet connection of a provider counts as. providers-svc measures it, by the address
// that the computer really calls from; a computer that says so of itself is not believed.
package uplink

// What stands at the other end of the connection.
const (
	Home       = "home"
	DataCenter = "datacenter"
)

// Whether its address stays.
const (
	Fixed    = "fixed"
	Changing = "changing"
)

// Unknown is the word for both of them while nobody knows. It is never shown as a home.
const Unknown = "unknown"

// Uplink is the internet connection of one computer.
type Uplink struct {
	Kind    string `json:"kind"`
	Address string `json:"address"`
}

// IsKind reports whether somebody can ask for it.
func IsKind(kind string) bool { return kind == Home || kind == DataCenter }

// OrUnknown is u with a word of this package in both places, whatever another version of a service has sent.
func (u Uplink) OrUnknown() Uplink {
	if !IsKind(u.Kind) {
		u.Kind = Unknown
	}
	if u.Address != Fixed && u.Address != Changing {
		u.Address = Unknown
	}
	return u
}
